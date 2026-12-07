package engine

import (
	"context"
	"errors"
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
