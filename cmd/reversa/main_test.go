package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reversa-project/reversa/internal/engine"
	"github.com/reversa-project/reversa/internal/kv"
	"github.com/reversa-project/reversa/internal/store"
)

func TestProcess(t *testing.T) {
	mode := os.Getenv("REVERSA_TEST_PROCESS")
	if mode == "" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	args = args[1:]
	if mode == "cli" {
		root := makeRoot()
		root.SetArgs(args)
		if e := root.Execute(); e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
		os.Exit(0)
	}
	c := context.Background()
	j, e := engine.Open(filepath.Join(args[0], "journal.sqlite"))
	mustChild(e)
	done, e := store.Lock(filepath.Join(args[0], "execution.lock"))
	mustChild(e)
	defer done()
	r, e := j.Run(c, args[1])
	mustChild(e)
	b, e := kv.Open(r.Target, false)
	mustChild(e)
	eng := engine.Engine{J: j, AfterMutation: func() { os.Exit(82) }}
	if mode == "crash-rollback" {
		mustChild(eng.Rollback(c, b, r.ID))
	} else {
		mustChild(eng.Forward(c, b, r.ID, false))
	}
	os.Exit(70)
}
func mustChild(e error) {
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(71)
	}
}
func child(t *testing.T, mode, in string, want int, args ...string) []byte {
	t.Helper()
	a := append([]string{"-test.run=^TestProcess$", "--"}, args...)
	cmd := exec.Command(os.Args[0], a...)
	cmd.Env = append(os.Environ(), "REVERSA_TEST_PROCESS="+mode)
	cmd.Stdin = strings.NewReader(in)
	out, e := cmd.CombinedOutput()
	code := 0
	if e != nil {
		if ee, ok := e.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatal(e)
		}
	}
	if code != want {
		t.Fatalf("%s %v: exit %d, want %d: %s", mode, args, code, want, out)
	}
	return out
}

type sandbox struct{ dir, state, target, yaml string }

func setup(t *testing.T) sandbox {
	t.Helper()
	d := t.TempDir()
	s := sandbox{d, filepath.Join(d, "journal"), filepath.Join(d, "provider", "target.db"), filepath.Join(d, "plan.yaml")}
	s.cli(t, "", 0, "target", "init", s.target)
	s.cli(t, "old", 0, "target", "set", s.target, "alpha")
	s.config(t, "- key: alpha\n  action: set\n  value: new\n- key: beta\n  action: set\n  value: secret-value\n")
	return s
}
func (s sandbox) cli(t *testing.T, in string, want int, a ...string) []byte {
	t.Helper()
	return child(t, "cli", in, want, append([]string{"--state-dir", s.state}, a...)...)
}
func (s sandbox) config(t *testing.T, ops string) {
	t.Helper()
	body := fmt.Sprintf("version: 1\nname: example\nprovider:\n  type: sqlite-kv\n  path: %q\nretries: 2\noperations:\n%s", s.target, ops)
	if e := os.WriteFile(s.yaml, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
}
func (s sandbox) plan(t *testing.T) string {
	t.Helper()
	out := s.cli(t, "", 0, "plan", s.yaml, "--json")
	if bytes.Contains(out, []byte("secret-value")) {
		t.Fatal("plan leaked a value")
	}
	var v struct{ ID string }
	if e := json.Unmarshal(out, &v); e != nil || len(v.ID) != 32 {
		t.Fatalf("invalid plan %s (%v)", out, e)
	}
	return v.ID
}
func (s sandbox) want(t *testing.T, key, value string, revision int, exists bool) {
	t.Helper()
	var r struct {
		Value    string
		Revision int
		Exists   bool
	}
	out := s.cli(t, "", 0, "target", "get", s.target, key)
	if e := json.Unmarshal(out, &r); e != nil || r.Exists != exists || r.Value != value || r.Revision != revision {
		t.Fatalf("got %s; expected %s/%d/%t (%v)", out, value, revision, exists, e)
	}
}
func TestCrashAfterEffectResumeAndRollback(t *testing.T) {
	s := setup(t)
	id := s.plan(t)
	s.want(t, "alpha", "old", 1, true)
	s.want(t, "beta", "", 0, false)
	child(t, "crash-apply", "", 82, s.state, id)
	s.want(t, "alpha", "new", 2, true)
	s.want(t, "beta", "", 0, false)
	if out := s.cli(t, "", 0, "status", id); !bytes.Contains(out, []byte("forward_intent")) {
		t.Fatal(string(out))
	}
	s.cli(t, "", 0, "resume", id)
	s.want(t, "alpha", "new", 2, true)
	s.want(t, "beta", "secret-value", 1, true)
	s.cli(t, "", 0, "verify", id)
	child(t, "crash-rollback", "", 82, s.state, id)
	s.want(t, "beta", "", 2, false)
	s.cli(t, "", 0, "resume", id)
	s.want(t, "alpha", "old", 3, true)
	s.want(t, "beta", "", 2, false)
	s.cli(t, "", 0, "verify", id)
}
func TestRollbackCrashReceiptConflictsAfterSameValueWrite(t *testing.T) {
	s := setup(t)
	s.cli(t, "prior", 0, "target", "set", s.target, "beta")
	id := s.plan(t)
	s.cli(t, "", 0, "apply", id)
	child(t, "crash-rollback", "", 82, s.state, id)
	s.want(t, "beta", "prior", 3, true)
	s.cli(t, "prior", 0, "target", "set", s.target, "beta")
	if out := s.cli(t, "", 1, "resume", id); !bytes.Contains(out, []byte("receipt no longer matches live state")) {
		t.Fatal(string(out))
	}
	s.want(t, "alpha", "new", 2, true)
	s.want(t, "beta", "prior", 4, true)
	if out := s.cli(t, "", 1, "verify", id); !bytes.Contains(out, []byte("run is not complete (rollback)")) {
		t.Fatal(string(out))
	}
}
func TestStalePlanDoesNotApplyAnyStep(t *testing.T) {
	s := setup(t)
	id := s.plan(t)
	s.cli(t, "outside", 0, "target", "set", s.target, "beta")
	if out := s.cli(t, "", 1, "apply", id); !bytes.Contains(out, []byte("stale plan")) || !bytes.Contains(out, []byte("create a fresh plan")) || !bytes.Contains(out, []byte(" status ")) {
		t.Fatal(string(out))
	}
	s.want(t, "alpha", "old", 1, true)
	s.want(t, "beta", "outside", 1, true)
}
func TestRollbackCannotClobberConcurrentChangeEvenWithSameValue(t *testing.T) {
	s := setup(t)
	id := s.plan(t)
	s.cli(t, "", 0, "apply", id)
	s.cli(t, "secret-value", 0, "target", "set", s.target, "beta")
	if out := s.cli(t, "", 1, "rollback", id); !bytes.Contains(out, []byte("revision changed")) {
		t.Fatal(string(out))
	}
	s.want(t, "beta", "secret-value", 2, true)
	s.want(t, "alpha", "new", 2, true)
}
func TestAmbiguousReceiptWithExternalChangeFailsClosed(t *testing.T) {
	s := setup(t)
	id := s.plan(t)
	child(t, "crash-apply", "", 82, s.state, id)
	s.cli(t, "outside", 0, "target", "set", s.target, "alpha")
	if out := s.cli(t, "", 1, "resume", id); !bytes.Contains(out, []byte("receipt no longer matches")) {
		t.Fatal(string(out))
	}
	s.cli(t, "", 1, "rollback", id)
	s.want(t, "alpha", "outside", 3, true)
	s.want(t, "beta", "", 0, false)
}
func TestExecutionLockAndStoredPlan(t *testing.T) {
	s := setup(t)
	id := s.plan(t)
	f, e := store.Lock(filepath.Join(s.state, "execution.lock"))
	if e != nil {
		t.Fatal(e)
	}
	s.cli(t, "", 1, "apply", id)
	f()
	s.config(t, "- key: alpha\n  action: set\n  value: changed-config\n")
	s.cli(t, "", 0, "apply", id)
	s.want(t, "alpha", "new", 2, true)
	s.cli(t, "", 1, "apply", id)
}
func TestDeleteRestoresAndRejectsUnknownOperation(t *testing.T) {
	s := setup(t)
	s.config(t, "- key: alpha\n  action: delete\n")
	id := s.plan(t)
	s.cli(t, "", 0, "apply", id)
	s.want(t, "alpha", "", 2, false)
	s.cli(t, "", 0, "rollback", id)
	s.want(t, "alpha", "old", 3, true)
	s.config(t, "- key: alpha\n  action: destroy\n")
	s.cli(t, "", 1, "plan", s.yaml)
}
func TestPlanReadOnlyTargetRejectsUnknownConfig(t *testing.T) {
	s := setup(t)
	f, e := os.OpenFile(s.yaml, os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		t.Fatal(e)
	}
	_, e = io.WriteString(f, "surprise: 1\n")
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	s.cli(t, "", 1, "plan", s.yaml)
	s.want(t, "alpha", "old", 1, true)
}

func TestReadablePlanAndExplicitApply(t *testing.T) {
	s := setup(t)
	s.state = filepath.Join(s.dir, "one journal's dir")
	out := string(s.cli(t, "", 0, "plan", s.yaml))
	for _, expected := range []string{"No target values changed.", "1 create, 1 update, 0 delete, 0 unchanged", "apply '", "'\\''"} {
		if !strings.Contains(out, expected) {
			t.Fatalf("missing %q in %s", expected, out)
		}
	}
	if strings.Contains(out, "secret-value") {
		t.Fatal("readable plan exposed a value")
	}
	s.want(t, "alpha", "old", 1, true)
	s.want(t, "beta", "", 0, false)
	last := strings.Split(strings.TrimSpace(out), "\n")
	args := strings.Fields(last[len(last)-1])
	id := strings.Trim(args[len(args)-1], "'")
	if len(id) != 32 {
		t.Fatalf("missing full run ID: %q", id)
	}
	if out := s.cli(t, "", 0, "apply", id); !bytes.Contains(out, []byte("Applied and verified")) {
		t.Fatal(string(out))
	}
	s.want(t, "alpha", "new", 2, true)
}

func TestDemoUsesOnlyItsOwnDatabases(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	state := filepath.Join(tmp, "unrelated-state")
	out := child(t, "cli", "", 0, "--state-dir", state, "demo")
	if !bytes.Contains(out, []byte("1 update, 1 delete")) {
		t.Fatal(string(out))
	}
	entries, err := os.ReadDir(tmp)
	if err != nil || len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "reversa-demo-") {
		t.Fatalf("expected only a demo directory: %v (%v)", entries, err)
	}
	demo := filepath.Join(tmp, entries[0].Name())
	s := sandbox{state: filepath.Join(demo, "journal"), target: filepath.Join(demo, "settings.sqlite")}
	s.want(t, "routing.department", "Support", 1, true)
	s.want(t, "routing.legacy-notice", "Legacy", 1, true)
}

func TestLargePreviewPointsToExactSavedPlan(t *testing.T) {
	s := setup(t)
	var operations strings.Builder
	for i := 0; i < 21; i++ {
		fmt.Fprintf(&operations, "- {key: k%d, action: set, value: new}\n", i)
	}
	s.config(t, operations.String())
	out := string(s.cli(t, "", 0, "plan", s.yaml))
	lines := strings.Split(strings.TrimSpace(out), "\n")
	apply := strings.Fields(lines[len(lines)-1])
	id := strings.Trim(apply[len(apply)-1], "'")
	if !strings.Contains(out, "Target: ") || !strings.Contains(out, "1 more. Review the full saved plan") || !strings.Contains(out, " status '"+id+"'") {
		t.Fatal(out)
	}
	var saved struct{ Steps []json.RawMessage }
	if err := json.Unmarshal(s.cli(t, "", 0, "status", id), &saved); err != nil || len(saved.Steps) != 21 {
		t.Fatalf("expected all 21 saved steps: %v (%v)", len(saved.Steps), err)
	}
}
