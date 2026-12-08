package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"unicode/utf8"

	"github.com/reversa-project/reversa/internal/config"
	"github.com/reversa-project/reversa/internal/engine"
	"github.com/reversa-project/reversa/internal/kv"
	"github.com/reversa-project/reversa/internal/store"
	p "github.com/reversa-project/reversa/provider"
	"github.com/spf13/cobra"
)

var version = "dev"

type summaries struct {
	Index            int             `json:"step"`
	Key              string          `json:"key"`
	State            string          `json:"state"`
	Reversibility    p.Reversibility `json:"reversibility"`
	BeforeExists     bool            `json:"before_exists"`
	AfterExists      bool            `json:"desired_exists"`
	ExpectedRevision int64           `json:"expected_revision"`
	AppliedRevision  int64           `json:"applied_revision,omitempty"`
	RestoredRevision int64           `json:"restored_revision,omitempty"`
	ApplyAttempts    int             `json:"apply_attempts"`
	RollbackAttempts int             `json:"rollback_attempts"`
}

func output(w io.Writer, x any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(x)
}
func statuses(c context.Context, w io.Writer, j *engine.Journal, id string, events, reveal bool) error {
	r, e := j.Run(c, id)
	if e != nil {
		return e
	}
	s, e := j.Steps(c, id)
	if e != nil {
		return e
	}
	out := make([]summaries, 0, len(s))
	for _, v := range s {
		out = append(out, summaries{v.N, v.Change.Key, v.State, v.Change.Reversibility, v.Change.Before.Exists, v.Change.Desired.Exists, v.Change.Before.Revision, v.After.Revision, v.Undo.Revision, v.ForwardTries, v.RollbackTries})
	}
	result := map[string]any{"id": r.ID, "name": r.Name, "mode": r.Mode, "pause_requested": r.Paused, "steps": out}
	if reveal {
		values := make([]map[string]any, 0, len(s))
		for _, v := range s {
			entry := map[string]any{"step": v.N}
			if v.Change.Before.Exists {
				entry["before"] = v.Change.Before.Value
			}
			if v.Change.Desired.Exists {
				entry["after"] = v.Change.Desired.Value
			}
			values = append(values, entry)
		}
		result["values"] = values
	}
	if events {
		v, e := j.Events(c, id)
		if e != nil {
			return e
		}
		result["events"] = v
	}
	return output(w, result)
}
func makeRoot() *cobra.Command {
	userDir, _ := os.UserConfigDir()
	if x := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(x) {
		userDir = x
	}
	root := &cobra.Command{Use: "reversa", Short: "Plan, verify, resume and safely compensate bulk operations", Version: version, SilenceUsage: true, SilenceErrors: true}
	var dir string
	root.PersistentFlags().StringVar(&dir, "state-dir", filepath.Join(userDir, "reversa"), "private directory containing the local execution journal")
	journal := func() (*engine.Journal, error) {
		path, e := filepath.Abs(dir)
		if e != nil {
			return nil, e
		}
		return engine.Open(filepath.Join(path, "journal.sqlite"))
	}
	var reveal, planJSON bool
	runPlan := func(cmd *cobra.Command, filename, stateDir string, reveal, asJSON bool) error {
		c := cmd.Context()
		cfg, e := config.Load(filename)
		if e != nil {
			return e
		}
		file := cfg.Provider.Path
		if !filepath.IsAbs(file) {
			file = filepath.Join(filepath.Dir(filename), file)
		}
		path, e := filepath.Abs(file)
		if e != nil {
			return e
		}
		b, e := kv.Open(path, false)
		if e != nil {
			return e
		}
		defer b.Close()
		identity, e := b.Identity(c)
		if e != nil {
			return e
		}
		changes := make([]p.Change, 0, len(cfg.Operations))
		for _, s := range cfg.Operations {
			var d p.State
			if s.Value != nil {
				d.Exists = true
				d.Value = *s.Value
			}
			ch, e := b.Plan(c, s.Key, d)
			if e != nil {
				return e
			}
			changes = append(changes, ch)
		}
		absState, e := filepath.Abs(stateDir)
		if e != nil {
			return e
		}
		j, e := engine.Open(filepath.Join(absState, "journal.sqlite"))
		if e != nil {
			return e
		}
		defer j.Close()
		id, e := j.Plan(c, cfg.Name, path, identity, cfg.Retries, changes)
		if e != nil {
			return e
		}
		if asJSON {
			return statuses(c, cmd.OutOrStdout(), j, id, false, reveal)
		}
		return printPlan(cmd.OutOrStdout(), cfg.Name, id, path, absState, changes, reveal)
	}
	plan := &cobra.Command{Use: "plan FILE", Short: "Preview and save a plan without writing target data", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return runPlan(cmd, args[0], dir, reveal, planJSON)
	}}
	plan.Flags().BoolVar(&planJSON, "json", false, "emit the plan as JSON for scripts")
	plan.Flags().BoolVar(&reveal, "show-values", false, "include potentially sensitive before/after values in output")
	root.AddCommand(plan)
	root.AddCommand(&cobra.Command{Use: "demo", Short: "Create an isolated sample and preview its changes", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			demo, err := prepareDemo(cmd.Context())
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Disposable demo: %q\nOnly this demo's database will be used.\n\n", demo); err != nil {
				return err
			}
			if err := runPlan(cmd, filepath.Join(demo, "migration.yaml"), filepath.Join(demo, "journal"), false, false); err != nil {
				return fmt.Errorf("demo at %q: %w", demo, err)
			}
			return nil
		}})
	var applyJSON bool
	for _, item := range []struct{ name, description string }{
		{"apply", "Execute a saved plan after validating its expected revisions"}, {"resume", "Resume forward execution or interrupted compensation"}, {"rollback", "Safely compensate attributable changes in reverse order"}, {"verify", "Check current target revisions against a completed run"}, {"pause", "Request a pause at the next operation boundary"}, {"status", "Show redacted operation status and journal events"},
	} {
		name := item.name
		runCmd := &cobra.Command{Use: name + " RUN_ID", Short: item.description, Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, a []string) error {
			c, id := cmd.Context(), a[0]
			j, e := journal()
			if e != nil {
				return e
			}
			defer j.Close()
			if name == "status" {
				return statuses(c, cmd.OutOrStdout(), j, id, true, false)
			}
			if name == "pause" {
				return j.Pause(c, id)
			}
			if name != "verify" {
				path, e := filepath.Abs(dir)
				if e != nil {
					return e
				}
				done, e := store.Lock(filepath.Join(path, "execution.lock"))
				if e != nil {
					return e
				}
				defer done()
			}
			r, e := j.Run(c, id)
			if e != nil {
				return e
			}
			b, e := kv.Open(r.Target, false)
			if e != nil {
				return e
			}
			defer b.Close()
			eng := engine.Engine{J: j}
			switch name {
			case "apply":
				e = eng.Forward(c, b, id, false)
			case "resume":
				if r.Mode == "rollback" {
					e = eng.Rollback(c, b, id)
				} else {
					e = eng.Forward(c, b, id, true)
				}
			case "rollback":
				e = eng.Rollback(c, b, id)
			case "verify":
				e = eng.Verify(c, b, id)
			}
			if e != nil {
				if name == "verify" {
					return fmt.Errorf("run %s: %w", id, e)
				}
				inspect, hintErr := nextCommand(dir, "status", id)
				if hintErr != nil {
					return fmt.Errorf("run %s stopped: %w", id, e)
				}
				if name == "apply" && errors.Is(e, p.ErrConflict) {
					if stopped, err := j.Run(c, id); err == nil && stopped.Mode == "plan" {
						return fmt.Errorf("run %s was not applied: %w\nReview the target and create a fresh plan before applying.\nInspect: %s", id, e, inspect)
					}
				}
				return fmt.Errorf("run %s stopped: %w\nInspect the journal before choosing whether to resume or roll back:\n  %s", id, e, inspect)
			}
			if name == "apply" && !applyJSON {
				inspect, hintErr := nextCommand(dir, "status", id)
				if hintErr != nil {
					_, err := fmt.Fprintf(cmd.OutOrStdout(), "Applied and verified plan %s.\n", id)
					return err
				}
				_, err := fmt.Fprintf(cmd.OutOrStdout(), "Applied and verified plan %s.\nInspect: %s\n", id, inspect)
				return err
			}
			return statuses(c, cmd.OutOrStdout(), j, id, false, false)
		}}
		if name == "apply" {
			runCmd.Flags().BoolVar(&applyJSON, "json", false, "emit the run status as JSON for scripts")
		}
		root.AddCommand(runCmd)
	}
	root.AddCommand(&cobra.Command{Use: "history", Short: "List execution runs", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		j, e := journal()
		if e != nil {
			return e
		}
		defer j.Close()
		r, e := j.Runs(cmd.Context())
		if e != nil {
			return e
		}
		for i := range r {
			r[i].Target = ""
			r[i].Identity = ""
		}
		return output(cmd.OutOrStdout(), r)
	}})
	target := &cobra.Command{Use: "target", Short: "Manage a local SQLite configuration store"}
	target.AddCommand(&cobra.Command{Use: "init DB", Short: "Initialize a private SQLite configuration store", Args: cobra.ExactArgs(1), RunE: func(_ *cobra.Command, a []string) error {
		path, e := filepath.Abs(a[0])
		if e != nil {
			return e
		}
		b, e := kv.Open(path, true)
		if e != nil {
			return e
		}
		return b.Close()
	}})
	target.AddCommand(&cobra.Command{Use: "set DB KEY", Short: "Set a target key from stdin (value never accepted as an argument)", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, a []string) error {
		if !config.ValidKey(a[1]) {
			return errors.New("invalid key")
		}
		v, e := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 65537))
		if e != nil {
			return e
		}
		if len(v) > 65536 || !utf8.Valid(v) {
			return errors.New("value must be valid UTF-8 of at most 64 KiB")
		}
		path, e := filepath.Abs(a[0])
		if e != nil {
			return e
		}
		b, e := kv.Open(path, false)
		if e != nil {
			return e
		}
		defer b.Close()
		return kv.DirectSet(cmd.Context(), b, a[1], string(v))
	}})
	target.AddCommand(&cobra.Command{Use: "get DB KEY", Short: "Inspect a target key and its revision", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, a []string) error {
		path, e := filepath.Abs(a[0])
		if e != nil {
			return e
		}
		b, e := kv.Open(path, false)
		if e != nil {
			return e
		}
		defer b.Close()
		s, e := b.Observe(cmd.Context(), a[1])
		if e != nil {
			return e
		}
		// Explicit target inspection displays values; journal output does not.
		return output(cmd.OutOrStdout(), s)
	}})
	root.AddCommand(target)
	return root
}
func main() {
	c, done := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer done()
	if e := makeRoot().ExecuteContext(c); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
