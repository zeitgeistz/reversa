package engine

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"testing"

	"github.com/reversa-project/reversa/internal/kv"
	p "github.com/reversa-project/reversa/provider"
)

// Intercept the provider boundary without changing the journal or coordinator.
type injected struct {
	p.Provider
	calls  int
	mutate func(context.Context, p.Mutation) (p.State, error)
	lookup func(context.Context, p.Mutation) (p.State, bool, error)
}

func (b *injected) Mutate(c context.Context, m p.Mutation) (p.State, error) {
	b.calls++
	return b.mutate(c, m)
}
func (b *injected) Lookup(c context.Context, m p.Mutation) (p.State, bool, error) {
	if b.lookup != nil {
		return b.lookup(c, m)
	}
	return b.Provider.Lookup(c, m)
}
func env(t *testing.T, retries int, kind p.Reversibility) (context.Context, Engine, *kv.KV, string) {
	t.Helper()
	c := context.Background()
	d := t.TempDir()
	target := filepath.Join(d, "target", "target.db")
	b, e := kv.Open(target, true)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { b.Close() })
	j, e := Open(filepath.Join(d, "journal", "journal.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { j.Close() })
	a, e := b.Plan(c, "alpha", p.State{Exists: true, Value: "next"})
	if e != nil {
		t.Fatal(e)
	}
	second, e := b.Plan(c, "beta", p.State{Exists: true, Value: "second"})
	if e != nil {
		t.Fatal(e)
	}
	a.Reversibility = kind
	ident, e := b.Identity(c)
	if e != nil {
		t.Fatal(e)
	}
	id, e := j.Plan(c, "tests", target, ident, retries, []p.Change{a, second})
	if e != nil {
		t.Fatal(e)
	}
	return c, Engine{J: j}, b, id
}
func TestRetryOnlyAfterProvingAbsence(t *testing.T) {
	c, e, b, id := env(t, 2, p.Reversible)
	b2 := &injected{Provider: b}
	b2.mutate = func(c context.Context, m p.Mutation) (p.State, error) {
		if b2.calls < 3 {
			return p.State{}, p.ErrRetryable
		}
		return b.Mutate(c, m)
	}
	if err := e.Forward(c, b2, id, false); err != nil {
		t.Fatal(err)
	}
	if b2.calls != 4 {
		t.Fatalf("unexpected calls %d", b2.calls)
	}
}
func TestUnknownReceiptPreventsBlindRetry(t *testing.T) {
	c, e, b, id := env(t, 8, p.Reversible)
	b2 := &injected{Provider: b, mutate: func(context.Context, p.Mutation) (p.State, error) { return p.State{}, p.ErrRetryable }, lookup: func(context.Context, p.Mutation) (p.State, bool, error) { return p.State{}, false, p.ErrUnknown }}
	if err := e.Forward(c, b2, id, false); !errors.Is(err, p.ErrUnknown) {
		t.Fatal(err)
	}
	if b2.calls != 1 {
		t.Fatalf("unsafe retry: %d calls", b2.calls)
	}
	if err := e.Rollback(c, b2, id); !errors.Is(err, p.ErrUnknown) {
		t.Fatal(err)
	}
	if b2.calls != 1 {
		t.Fatal("rollback wrote an uncertain step")
	}
}
func TestPauseAfterWriteThenResume(t *testing.T) {
	c, e, b, id := env(t, 1, p.Reversible)
	e.AfterMutation = func() {
		if err := e.J.Pause(c, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Forward(c, b, id, false); err == nil {
		t.Fatal("pause did not stop run")
	}
	a, _ := b.Observe(c, "alpha")
	z, _ := b.Observe(c, "beta")
	if !a.Exists || z.Exists {
		t.Fatalf("unexpected checkpoint: %v %v", a, z)
	}
	e.AfterMutation = nil
	if err := e.Forward(c, b, id, true); err != nil {
		t.Fatal(err)
	}
}
func TestUnprovenReversibilityRefusedBeforeMutation(t *testing.T) {
	for _, kind := range []p.Reversibility{p.Irreversible, p.Conditional, ""} {
		t.Run(string(kind), func(t *testing.T) {
			c, e, b, id := env(t, 1, kind)
			b2 := &injected{Provider: b}
			if err := e.Forward(c, b2, id, false); err == nil || b2.calls != 0 {
				t.Fatalf("err=%v calls=%d", err, b2.calls)
			}
		})
	}
}
func TestRetryBudgetIsPersistent(t *testing.T) {
	c, e, b, id := env(t, 1, p.Reversible)
	b2 := &injected{Provider: b, mutate: func(context.Context, p.Mutation) (p.State, error) { return p.State{}, p.ErrRetryable }}
	if err := e.Forward(c, b2, id, false); !errors.Is(err, p.ErrRetryable) {
		t.Fatal(err)
	}
	if err := e.Forward(c, b2, id, true); err == nil || b2.calls != 2 {
		t.Fatalf("err=%v calls=%d", err, b2.calls)
	}
	if err := e.Rollback(c, b2, id); err != nil {
		t.Fatal(err)
	}
}

func TestResumeConflictsOnNoopRevisionDrift(t *testing.T) {
	c, e, b, id := env(t, 1, p.Reversible)
	run, err := e.J.Run(c, id)
	if err != nil {
		t.Fatal(err)
	}
	steps, err := e.J.Steps(c, id)
	if err != nil {
		t.Fatal(err)
	}
	betaDesired := steps[1].Change.Desired
	if err := kv.DirectSet(c, b, "beta", betaDesired.Value); err != nil {
		t.Fatal(err)
	}
	beta, err := b.Plan(c, "beta", betaDesired)
	if err != nil {
		t.Fatal(err)
	}
	id, err = e.J.Plan(c, run.Name, run.Target, run.Identity, run.Retries, []p.Change{steps[0].Change, beta})
	if err != nil {
		t.Fatal(err)
	}

	b2 := &injected{Provider: b, mutate: b.Mutate}
	e.AfterMutation = func() {
		if err := e.J.Pause(c, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.Forward(c, b2, id, false); err == nil {
		t.Fatal("pause did not stop forward execution at beta")
	}
	steps, err = e.J.Steps(c, id)
	if err != nil {
		t.Fatal(err)
	}
	if steps[0].State != "verified" || steps[1].State != "noop" || b2.calls != 1 {
		t.Fatalf("after pause: alpha=%s beta=%s mutation calls=%d", steps[0].State, steps[1].State, b2.calls)
	}

	if err := kv.DirectSet(c, b, "beta", beta.Before.Value); err != nil {
		t.Fatal(err)
	}
	want := beta.Before
	want.Revision++
	e.AfterMutation = nil
	if err := e.Forward(c, b2, id, true); !errors.Is(err, p.ErrConflict) {
		t.Fatalf("resume error = %v, want %v", err, p.ErrConflict)
	}
	run, err = e.J.Run(c, id)
	if err != nil {
		t.Fatal(err)
	}
	if run.Mode != "forward" || b2.calls != 1 {
		t.Fatalf("after resume: mode=%s mutation calls=%d", run.Mode, b2.calls)
	}
	live, err := b.Observe(c, "beta")
	if err != nil {
		t.Fatal(err)
	}
	if live != want {
		t.Fatalf("beta after resume = %+v, want %+v", live, want)
	}
}

type verifyIdentityHook struct {
	p.Provider
	beforeIdentity func(context.Context)
}

func (b verifyIdentityHook) Identity(c context.Context) (string, error) {
	b.beforeIdentity(c)
	return b.Provider.Identity(c)
}

func TestVerifyDuringPartialRollback(t *testing.T) {
	c, e, b, id := env(t, 1, p.Reversible)
	if err := e.Forward(c, b, id, false); err != nil {
		t.Fatal(err)
	}

	rollback := e
	rollback.AfterMutation = func() {
		if err := rollback.J.Pause(c, id); err != nil {
			t.Fatal(err)
		}
	}
	wrapped := verifyIdentityHook{
		Provider: b,
		beforeIdentity: func(c context.Context) {
			if err := rollback.Rollback(c, b, id); err == nil || err.Error() != "paused at operation boundary; resume to continue" {
				t.Fatalf("rollback error = %v, want pause at operation boundary", err)
			}
		},
	}
	verifyErr := e.Verify(c, wrapped, id)

	run, err := e.J.Run(c, id)
	if err != nil {
		t.Fatal(err)
	}
	steps, err := e.J.Steps(c, id)
	if err != nil {
		t.Fatal(err)
	}
	if run.Mode != "rollback" || !run.Paused || len(steps) != 2 || steps[0].State != "verified" || steps[1].State != "rolled_back" {
		t.Fatalf("expected rollback to pause after compensating beta: mode=%s paused=%t steps=%+v", run.Mode, run.Paused, steps)
	}

	if verifyErr == nil {
		t.Fatal("Verify accepted a partially rolled-back run")
	}
	if verifyErr.Error() == "run is not complete (rollback); inspect status" {
		return
	}
	if !errors.Is(verifyErr, p.ErrConflict) || verifyErr.Error() != "step 2: "+p.ErrConflict.Error() {
		t.Fatalf("Verify error = %v, want incomplete rollback mode or beta revision conflict", verifyErr)
	}
}

func revisionBoundaryRun(t *testing.T, revision int64, includeAlpha bool) (context.Context, Engine, *kv.KV, string) {
	t.Helper()
	c, e, b, id := env(t, 1, p.Reversible)
	run, err := e.J.Run(c, id)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite3", run.Target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.ExecContext(c, "INSERT INTO entries(key,revision,present,value) VALUES (?,?,1,?)", "beta", revision, "before"); err != nil {
		t.Fatal(err)
	}
	steps, err := e.J.Steps(c, id)
	if err != nil {
		t.Fatal(err)
	}
	beta, err := b.Plan(c, "beta", steps[1].Change.Desired)
	if err != nil {
		t.Fatal(err)
	}
	changes := []p.Change{beta}
	if includeAlpha {
		changes = []p.Change{steps[0].Change, beta}
	}
	id, err = e.J.Plan(c, run.Name, run.Target, run.Identity, run.Retries, changes)
	if err != nil {
		t.Fatal(err)
	}
	return c, e, b, id
}

func TestForwardRefusesInsufficientRollbackRevision(t *testing.T) {
	t.Run("preflight", func(t *testing.T) {
		c, e, b, id := revisionBoundaryRun(t, math.MaxInt64-1, true)
		counted := &injected{Provider: b, mutate: b.Mutate}
		if err := e.Forward(c, counted, id, false); err == nil || err.Error() != "step 2: insufficient revision headroom for rollback" {
			t.Fatalf("preflight error = %v", err)
		}
		events, err := e.J.Events(c, id)
		if err != nil {
			t.Fatal(err)
		}
		if counted.calls != 0 || len(events) != 1 || events[0].Kind != "planned" {
			t.Fatalf("mutation calls = %d, journal events = %+v", counted.calls, events)
		}
	})

	t.Run("resume before first intent", func(t *testing.T) {
		c, e, b, id := revisionBoundaryRun(t, math.MaxInt64-1, false)
		if err := e.J.Mode(c, id, "forward"); err != nil {
			t.Fatal(err)
		}
		counted := &injected{Provider: b, mutate: b.Mutate}
		if err := e.Forward(c, counted, id, true); err == nil || err.Error() != "step 1: insufficient revision headroom for rollback" {
			t.Fatalf("resume error = %v", err)
		}
		steps, err := e.J.Steps(c, id)
		if err != nil {
			t.Fatal(err)
		}
		if counted.calls != 0 || steps[0].State != "planned" || steps[0].ForwardTries != 0 {
			t.Fatalf("mutation calls = %d, step = %+v", counted.calls, steps[0])
		}
	})
}

func TestLastSafeForwardRevisionCanRollBack(t *testing.T) {
	c, e, b, id := revisionBoundaryRun(t, math.MaxInt64-2, true)
	if err := e.Forward(c, b, id, false); err != nil {
		t.Fatal(err)
	}
	applied, err := b.Observe(c, "beta")
	if want := (p.State{Revision: math.MaxInt64 - 1, Exists: true, Value: "second"}); err != nil || applied != want {
		t.Fatalf("applied state = %+v, err = %v, want %+v", applied, err, want)
	}
	if err := e.Rollback(c, b, id); err != nil {
		t.Fatal(err)
	}
	restored, err := b.Observe(c, "beta")
	if want := (p.State{Revision: math.MaxInt64, Exists: true, Value: "before"}); err != nil || restored != want {
		t.Fatalf("restored state = %+v, err = %v, want %+v", restored, err, want)
	}
	if err := e.Verify(c, b, id); err != nil {
		t.Fatal(err)
	}
}
