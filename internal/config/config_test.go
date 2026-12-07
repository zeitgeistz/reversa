package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStrictPlanValidation(t *testing.T) {
	const base = "version: 1\nname: test\nprovider: {type: sqlite-kv, path: data.db}\n"
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"valid", "operations: [{key: first, action: set, value: 'first value'}]", true},
		{"unknown field", "wat: 1\noperations: [{key: first, action: delete}]", false},
		{"multi-document", "operations: [{key: first, action: delete}]\n---\n{}", false},
		{"duplicate keys", "operations: [{key: first, action: delete}, {key: first, action: delete}]", false},
		{"unsafe action", "operations: [{key: first, action: exec}]", false},
		{"retry limit", "retries: 9\noperations: [{key: first, action: delete}]", false},
		{"delete value", "operations: [{key: first, action: delete, value: y}]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "plan.yaml")
			if e := os.WriteFile(p, []byte(base+tc.body+"\n"), 0600); e != nil {
				t.Fatal(e)
			}
			if _, e := Load(p); (e == nil) != tc.ok {
				t.Fatalf("unexpected validation result: %v", e)
			}
		})
	}
}
