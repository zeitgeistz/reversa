// Package engine coordinates journaled execution without assuming atomicity
// between the journal and the target provider.
package engine

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/reversa-project/reversa/internal/store"
	p "github.com/reversa-project/reversa/provider"
)

const schema = `
CREATE TABLE runs(id TEXT PRIMARY KEY, name TEXT NOT NULL, target TEXT NOT NULL, identity TEXT NOT NULL, retries INTEGER NOT NULL, paused INTEGER NOT NULL DEFAULT 0, mode TEXT NOT NULL DEFAULT 'plan', created TEXT NOT NULL);
CREATE TABLE steps(run TEXT NOT NULL REFERENCES runs(id), n INTEGER NOT NULL, change BLOB NOT NULL, state TEXT NOT NULL DEFAULT 'planned', after BLOB, undo BLOB, forward_tries INTEGER NOT NULL DEFAULT 0, rollback_tries INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(run,n));
CREATE TABLE events(seq INTEGER PRIMARY KEY, run TEXT NOT NULL REFERENCES runs(id), n INTEGER, event TEXT NOT NULL, at TEXT NOT NULL);
CREATE INDEX events_run_seq ON events(run,seq);`

type Journal struct{ db *sql.DB }

// Engine hooks are only for in-process tests or instrumentation. They run after
// a committed provider response, before the engine verifies and journals it.
type Engine struct {
	J             *Journal
	AfterMutation func()
}
type Run struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Mode             string `json:"mode"`
	Created          string `json:"created"`
	Paused           bool   `json:"pause_requested"`
	Target, Identity string `json:"-"`
	Retries          int    `json:"-"`
}
type Step struct {
	N                           int
	Change                      p.Change
	State                       string
	After, Undo                 p.State
	ForwardTries, RollbackTries int
}

func Open(path string) (*Journal, error) {
	db, e := store.Open(path, true)
	if e != nil {
		return nil, e
	}
	if e = store.Migrate(db, schema, 0x52564a4c); e != nil {
		db.Close()
		return nil, e
	}
	return &Journal{db}, nil
}
func (j *Journal) Close() error { return j.db.Close() }
func now() string               { return time.Now().UTC().Format(time.RFC3339Nano) }
func event(c context.Context, tx *sql.Tx, id string, n any, kind string) error {
	_, e := tx.ExecContext(c, "INSERT INTO events(run,n,event,at) VALUES(?,?,?,?)", id, n, kind, now())
	return e
}
func (j *Journal) tx(c context.Context, fn func(*sql.Tx) error) error {
	tx, e := j.db.BeginTx(c, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if e = fn(tx); e != nil {
		return e
	}
	return tx.Commit()
}
func (j *Journal) Plan(c context.Context, name, target, identity string, retries int, changes []p.Change) (string, error) {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		return "", e
	}
	id := hex.EncodeToString(b[:])
	err := j.tx(c, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(c, "INSERT INTO runs(id,name,target,identity,retries,created) VALUES(?,?,?,?,?,?)", id, name, target, identity, retries, now()); e != nil {
			return e
		}
		for i, ch := range changes {
			buf, e := json.Marshal(ch)
			if e != nil {
				return e
			}
			st := "planned"
			if equalValue(ch.Before, ch.Desired) {
				st = "noop"
			}
			if _, e = tx.ExecContext(c, "INSERT INTO steps(run,n,change,state) VALUES(?,?,?,?)", id, i+1, buf, st); e != nil {
				return e
			}
		}
		return event(c, tx, id, nil, "planned")
	})
	return id, err
}

type journalReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (j *Journal) Run(c context.Context, id string) (Run, error) {
	return readRun(c, j.db, id)
}

func readRun(c context.Context, q journalReader, id string) (Run, error) {
	var r Run
	e := q.QueryRowContext(c, "SELECT id,name,mode,created,paused,target,identity,retries FROM runs WHERE id=?", id).Scan(&r.ID, &r.Name, &r.Mode, &r.Created, &r.Paused, &r.Target, &r.Identity, &r.Retries)
	if errors.Is(e, sql.ErrNoRows) {
		e = errors.New("unknown run ID")
	}
	return r, e
}
func (j *Journal) Runs(c context.Context) ([]Run, error) {
	rows, e := j.db.QueryContext(c, "SELECT id,name,mode,created,paused FROM runs ORDER BY created DESC")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var r Run
		if e = rows.Scan(&r.ID, &r.Name, &r.Mode, &r.Created, &r.Paused); e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type Event struct {
	Seq  int    `json:"seq"`
	Step *int   `json:"step,omitempty"`
	Kind string `json:"kind"`
	At   string `json:"at"`
}

func (j *Journal) Events(c context.Context, id string) ([]Event, error) {
	rows, e := j.db.QueryContext(c, "SELECT seq,n,event,at FROM events WHERE run=? ORDER BY seq", id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var v Event
		if e = rows.Scan(&v.Seq, &v.Step, &v.Kind, &v.At); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (j *Journal) Steps(c context.Context, id string) ([]Step, error) {
	return readSteps(c, j.db, id)
}

func readSteps(c context.Context, q journalReader, id string) ([]Step, error) {
	rows, e := q.QueryContext(c, "SELECT n,change,state,after,undo,forward_tries,rollback_tries FROM steps WHERE run=? ORDER BY n", id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Step{}
	for rows.Next() {
		var s Step
		var raw, a, u []byte
		if e = rows.Scan(&s.N, &raw, &s.State, &a, &u, &s.ForwardTries, &s.RollbackTries); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(raw, &s.Change); e != nil {
			return nil, e
		}
		if a != nil {
			if e = json.Unmarshal(a, &s.After); e != nil {
				return nil, e
			}
		}
		if u != nil {
			if e = json.Unmarshal(u, &s.Undo); e != nil {
				return nil, e
			}
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
func (j *Journal) Mode(c context.Context, id, mode string) error {
	return j.tx(c, func(tx *sql.Tx) error {
		out, e := tx.ExecContext(c, "UPDATE runs SET mode=?, paused=CASE WHEN ? IN ('forward','rollback') THEN 0 ELSE paused END WHERE id=?", mode, mode, id)
		if e != nil {
			return e
		}
		if n, e := out.RowsAffected(); e != nil || n != 1 {
			return errors.New("unknown run ID")
		}
		return event(c, tx, id, nil, mode)
	})
}
func (j *Journal) Pause(c context.Context, id string) error {
	return j.tx(c, func(tx *sql.Tx) error {
		out, e := tx.ExecContext(c, "UPDATE runs SET paused=1 WHERE id=? AND mode IN ('forward','rollback')", id)
		if e != nil {
			return e
		}
		if n, e := out.RowsAffected(); e != nil || n != 1 {
			return errors.New("only an active execution can be paused")
		}
		return event(c, tx, id, nil, "pause_requested")
	})
}
func (j *Journal) transition(c context.Context, id string, s *Step, to string, observed *p.State, undo bool, attempt bool, kind string) error {
	e := j.tx(c, func(tx *sql.Tx) error {
		var a, u []byte
		if observed != nil {
			b, e := json.Marshal(observed)
			if e != nil {
				return e
			}
			if undo {
				u = b
			} else {
				a = b
			}
		}
		f, r := 0, 0
		if attempt {
			if undo {
				r = 1
			} else {
				f = 1
			}
		}
		x, e := tx.ExecContext(c, `UPDATE steps SET state=?,after=coalesce(?,after),undo=coalesce(?,undo),forward_tries=forward_tries+?,rollback_tries=rollback_tries+? WHERE run=? AND n=? AND state=?`, to, a, u, f, r, id, s.N, s.State)
		if e != nil {
			return e
		}
		if n, e := x.RowsAffected(); e != nil || n != 1 {
			return errors.New("journal transition was superseded")
		}
		return event(c, tx, id, s.N, kind)
	})
	if e == nil {
		s.State = to
		if observed != nil {
			if undo {
				s.Undo = *observed
			} else {
				s.After = *observed
			}
		}
		if attempt {
			if undo {
				s.RollbackTries++
			} else {
				s.ForwardTries++
			}
		}
	}
	return e
}
func equalValue(a, b p.State) bool { return a.Exists == b.Exists && (!a.Exists || a.Value == b.Value) }
func checkForwardRevision(s Step) error {
	if !equalValue(s.Change.Before, s.Change.Desired) && s.Change.Before.Revision > math.MaxInt64-2 {
		return fmt.Errorf("step %d: insufficient revision headroom for rollback", s.N)
	}
	return nil
}

func mutation(id string, s Step, undo bool) p.Mutation {
	token := fmt.Sprintf("%s/%d", id, s.N)
	if undo {
		return p.Mutation{Token: token + "/undo", Key: s.Change.Key, Expected: s.After, Desired: s.Change.Before}
	}
	return p.Mutation{Token: token + "/apply", Key: s.Change.Key, Expected: s.Change.Before, Desired: s.Change.Desired}
}

// reconcile returns true only after a receipt was observed and the exact
// revision and result were verified. Absence never proves that the old target
// revision is still current.
func (e Engine) reconcile(c context.Context, b p.Provider, id string, s *Step, undo bool) (bool, error) {
	m := mutation(id, *s, undo)
	result, found, err := b.Lookup(c, m)
	if err != nil {
		return false, fmt.Errorf("step %d: %w (receipt lookup)", s.N, p.ErrUnknown)
	}
	if !found {
		return false, nil
	}
	live, err := b.Observe(c, m.Key)
	if err != nil {
		return false, fmt.Errorf("step %d: %w (verification read)", s.N, p.ErrUnknown)
	}
	if live != result || !equalValue(result, m.Desired) || result.Revision <= m.Expected.Revision {
		return false, fmt.Errorf("step %d: %w (receipt no longer matches live state)", s.N, p.ErrConflict)
	}
	st := "verified"
	if undo {
		st = "rolled_back"
	}
	return true, e.J.transition(c, id, s, st, &result, undo, false, st)
}
func (e Engine) checkpoint(c context.Context, id string) error {
	if err := c.Err(); err != nil {
		return err
	}
	r, err := e.J.Run(c, id)
	if err != nil {
		return err
	}
	if r.Paused {
		return errors.New("paused at operation boundary; resume to continue")
	}
	return nil
}
func (e Engine) execute(c context.Context, b p.Provider, r Run, s *Step, undo bool) error {
	state := "forward_intent"
	if undo {
		state = "rollback_intent"
	}
	attempts := &s.ForwardTries
	if undo {
		attempts = &s.RollbackTries
	}
	for {
		if err := e.checkpoint(c, r.ID); err != nil {
			return err
		}
		if s.State == state {
			found, err := e.reconcile(c, b, r.ID, s, undo)
			if err != nil || found {
				return err
			}
		}
		if !undo {
			if err := checkForwardRevision(*s); err != nil {
				return err
			}
		}
		if *attempts >= 1+r.Retries {
			return fmt.Errorf("step %d: mutation budget exhausted; inspect or roll back", s.N)
		}
		if err := e.J.transition(c, r.ID, s, state, nil, undo, true, state); err != nil {
			return err
		}
		m := mutation(r.ID, *s, undo)
		_, err := b.Mutate(c, m)
		if err == nil && e.AfterMutation != nil {
			e.AfterMutation()
		}
		// Even a successful response is not verification.
		found, re := e.reconcile(c, b, r.ID, s, undo)
		if re != nil || found {
			return re
		}
		if err == nil {
			return fmt.Errorf("step %d: %w (success without receipt)", s.N, p.ErrUnknown)
		}
		if errors.Is(err, p.ErrConflict) {
			return fmt.Errorf("step %d: %w", s.N, p.ErrConflict)
		}
		if !errors.Is(err, p.ErrRetryable) {
			return fmt.Errorf("step %d: %w (no authoritative success)", s.N, p.ErrUnknown)
		}
		if *attempts >= 1+r.Retries {
			return fmt.Errorf("step %d: %w; budget exhausted", s.N, p.ErrRetryable)
		}
		timer := time.NewTimer(100 * time.Millisecond << (*attempts - 1))
		select {
		case <-c.Done():
			timer.Stop()
			return c.Err()
		case <-timer.C:
		}
	}
}
func (e Engine) checked(c context.Context, b p.Provider, id string) (Run, []Step, error) {
	r, err := e.J.Run(c, id)
	if err != nil {
		return r, nil, err
	}
	if err := checkIdentity(c, b, r.Identity); err != nil {
		return r, nil, err
	}
	steps, err := e.J.Steps(c, id)
	return r, steps, err
}

func checkIdentity(c context.Context, b p.Provider, want string) error {
	identity, err := b.Identity(c)
	if err != nil {
		return err
	}
	if identity != want {
		return errors.New("provider identity changed; refusing to use a different target")
	}
	return nil
}

// Forward starts a fresh plan or resumes previously attempted forward work.
func (e Engine) Forward(c context.Context, b p.Provider, id string, resume bool) error {
	r, steps, err := e.checked(c, b, id)
	if err != nil {
		return err
	}
	if (!resume && r.Mode != "plan") || (resume && r.Mode != "forward") {
		return fmt.Errorf("cannot execute in mode %s", r.Mode)
	}
	if !resume {
		// Full preflight before the first write. All later effects still use CAS.
		for _, s := range steps {
			if s.Change.Reversibility != p.Reversible {
				return fmt.Errorf("step %d: reversibility is not guaranteed; refusing to apply", s.N)
			}
			live, err := b.Observe(c, s.Change.Key)
			if err != nil {
				return err
			}
			if live != s.Change.Before {
				return fmt.Errorf("step %d: stale plan: %w", s.N, p.ErrConflict)
			}
			if err := checkForwardRevision(s); err != nil {
				return err
			}
		}
	}
	if err = e.J.Mode(c, id, "forward"); err != nil {
		return err
	}
	for i := range steps {
		s := &steps[i]
		if s.State == "verified" {
			continue
		}
		if s.State == "noop" {
			if err := e.checkpoint(c, id); err != nil {
				return err
			}
			live, err := b.Observe(c, s.Change.Key)
			if err != nil {
				return err
			}
			if live != s.Change.Before {
				return fmt.Errorf("step %d: stale no-op: %w", s.N, p.ErrConflict)
			}
			continue
		}
		if s.State != "planned" && s.State != "forward_intent" {
			return errors.New("unexpected forward step state")
		}
		if s.Change.Reversibility != p.Reversible {
			return errors.New("unsupported reversibility class")
		}
		if err = e.execute(c, b, r, s, false); err != nil {
			return err
		}
	}
	return e.J.Mode(c, id, "verified")
}
func (e Engine) Rollback(c context.Context, b p.Provider, id string) error {
	r, steps, err := e.checked(c, b, id)
	if err != nil {
		return err
	}
	if r.Mode != "verified" && r.Mode != "forward" && r.Mode != "rollback" {
		return fmt.Errorf("cannot roll back in mode %s", r.Mode)
	}
	if err = e.J.Mode(c, id, "rollback"); err != nil {
		return err
	}
	for i := len(steps) - 1; i >= 0; i-- {
		if err = e.checkpoint(c, id); err != nil {
			return err
		}
		s := &steps[i]
		switch s.State {
		case "noop", "planned", "rolled_back", "not_applied":
			continue
		case "forward_intent":
			found, re := e.reconcile(c, b, id, s, false)
			if re != nil {
				return re
			}
			if !found {
				if re = e.J.transition(c, id, s, "not_applied", nil, false, false, "confirmed_not_applied"); re != nil {
					return re
				}
				continue
			}
		case "verified", "rollback_intent":
		default:
			return errors.New("unexpected rollback step state")
		}
		if s.Change.Reversibility != p.Reversible {
			return fmt.Errorf("step %d: cannot safely reverse", s.N)
		}
		if err = e.execute(c, b, r, s, true); err != nil {
			return err
		}
	}
	return e.J.Mode(c, id, "rolled_back")
}
func (e Engine) Verify(c context.Context, b p.Provider, id string) error {
	var r Run
	var steps []Step
	if err := e.J.tx(c, func(tx *sql.Tx) error {
		var err error
		r, err = readRun(c, tx, id)
		if err != nil {
			return err
		}
		steps, err = readSteps(c, tx, id)
		return err
	}); err != nil {
		return err
	}
	if err := checkIdentity(c, b, r.Identity); err != nil {
		return err
	}
	if r.Mode != "verified" && r.Mode != "rolled_back" {
		return fmt.Errorf("run is not complete (%s); inspect status", r.Mode)
	}
	for _, s := range steps {
		var want p.State
		switch s.State {
		case "noop", "planned", "not_applied":
			want = s.Change.Before
		case "verified":
			want = s.After
		case "rolled_back":
			want = s.Undo
		default:
			return fmt.Errorf("step %d is not verifiable", s.N)
		}
		live, err := b.Observe(c, s.Change.Key)
		if err != nil {
			return err
		}
		if live != want {
			return fmt.Errorf("step %d: %w", s.N, p.ErrConflict)
		}
	}
	return nil
}
