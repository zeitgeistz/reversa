package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/reversa-project/reversa/internal/kv"
	p "github.com/reversa-project/reversa/provider"
)

// Return a command for POSIX shells (the supported Linux and macOS CLI).
// Single quotes make paths literal, including dollar signs and backticks.
func nextCommand(stateDir, action, id string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	dir, err := filepath.Abs(stateDir)
	if err != nil {
		return "", err
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	return quote(exe) + " --state-dir " + quote(dir) + " " + action + " " + quote(id), nil
}

func printPlan(w io.Writer, name, id, target, stateDir string, changes []p.Change, reveal bool) error {
	apply, err := nextCommand(stateDir, "apply", id)
	if err != nil {
		return err
	}
	var out strings.Builder
	fmt.Fprintf(&out, "Plan: %s (%s)\nTarget: %q\nNo target values changed.\n", name, id, target)
	if reveal {
		fmt.Fprintln(&out, "Values shown on request; do not share this output.")
	}
	labels := make([]string, len(changes))
	counts := map[string]int{}
	for i, ch := range changes {
		var label string
		switch {
		case ch.Before.Exists == ch.Desired.Exists && (!ch.Before.Exists || ch.Before.Value == ch.Desired.Value):
			label = "unchanged"
		case !ch.Desired.Exists:
			label = "delete"
		case !ch.Before.Exists:
			label = "create"
		default:
			label = "update"
		}
		labels[i] = label
		counts[label]++
	}
	fmt.Fprintf(&out, "%d create, %d update, %d delete, %d unchanged\n\n", counts["create"], counts["update"], counts["delete"], counts["unchanged"])
	for i, ch := range changes {
		if i == 20 {
			inspect, err := nextCommand(stateDir, "status", id)
			if err != nil {
				return err
			}
			fmt.Fprintf(&out, "  ... %d more. Review the full saved plan before applying:\n  %s\n", len(changes)-i, inspect)
			break
		}
		fmt.Fprintf(&out, "  %-9s  %s", labels[i], ch.Key)
		if reveal {
			if ch.Before.Exists {
				fmt.Fprintf(&out, "  before=%q", ch.Before.Value)
			}
			if ch.Desired.Exists {
				fmt.Fprintf(&out, "  after=%q", ch.Desired.Value)
			}
		}
		fmt.Fprintln(&out)
	}
	// A file can disappear later, but a saved plan is never inferred from YAML again.
	fmt.Fprintf(&out, "\nAfter reviewing the plan, apply it with:\n  %s\n", apply)
	_, err = io.WriteString(w, out.String())
	return err
}

func prepareDemo(ctx context.Context) (string, error) {
	dir, err := os.MkdirTemp("", "reversa-demo-")
	if err != nil {
		return "", err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	target, err := kv.Open(filepath.Join(dir, "settings.sqlite"), true)
	if err != nil {
		return "", fmt.Errorf("demo at %q: %w", dir, err)
	}
	defer target.Close()
	if err := kv.DirectSet(ctx, target, "routing.department", "Support"); err != nil {
		return "", fmt.Errorf("demo at %q: %w", dir, err)
	}
	if err := kv.DirectSet(ctx, target, "routing.legacy-notice", "Legacy"); err != nil {
		return "", fmt.Errorf("demo at %q: %w", dir, err)
	}
	const sample = "version: 1\nname: disposable-demo\nprovider:\n  type: sqlite-kv\n  path: settings.sqlite\noperations:\n  - {key: routing.department, action: set, value: Operations}\n  - {key: routing.legacy-notice, action: delete}\n"
	if err := os.WriteFile(filepath.Join(dir, "migration.yaml"), []byte(sample), 0600); err != nil {
		return "", fmt.Errorf("demo at %q: %w", dir, err)
	}
	return dir, nil
}
