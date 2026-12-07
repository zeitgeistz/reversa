package config

import (
	"bytes"
	"errors"
	"fmt"
	"gopkg.in/yaml.v3"
	"io"
	"os"
	"regexp"
	"strings"
)

type Operation struct {
	Key    string  `yaml:"key"`
	Action string  `yaml:"action"`
	Value  *string `yaml:"value"`
}
type Config struct {
	Version  int    `yaml:"version"`
	Name     string `yaml:"name"`
	Provider struct {
		Type string `yaml:"type"`
		Path string `yaml:"path"`
	} `yaml:"provider"`
	Retries    int         `yaml:"retries"`
	Operations []Operation `yaml:"operations"`
}

var key = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:/-]{0,199}$`)

func ValidKey(s string) bool { return key.MatchString(s) }

func Load(path string) (Config, error) {
	var c Config
	f, e := os.Open(path)
	if e != nil {
		return c, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if e != nil {
		return c, e
	}
	if len(b) > 1<<20 {
		return c, errors.New("YAML exceeds 1 MiB")
	}
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if e = d.Decode(&c); e != nil {
		return c, errors.New("invalid YAML or unknown field (values omitted)")
	}
	var extra yaml.Node
	if e = d.Decode(&extra); e != io.EOF {
		return c, errors.New("expected exactly one YAML document")
	}
	if c.Version != 1 || !key.MatchString(c.Name) || c.Provider.Type != "sqlite-kv" || strings.TrimSpace(c.Provider.Path) == "" {
		return c, errors.New("require version: 1, a valid name, and sqlite-kv provider path")
	}
	if c.Retries < 0 || c.Retries > 8 || len(c.Operations) == 0 || len(c.Operations) > 10000 {
		return c, errors.New("require 1–10000 operations and 0–8 retries")
	}
	seen := map[string]bool{}
	for i, op := range c.Operations {
		if !key.MatchString(op.Key) || seen[op.Key] {
			return c, fmt.Errorf("operation %d has invalid or duplicate key", i+1)
		}
		seen[op.Key] = true
		if (op.Action == "set" && op.Value != nil && len(*op.Value) <= 65536) || (op.Action == "delete" && op.Value == nil) {
			continue
		}
		return c, fmt.Errorf("operation %d: use set with a <=64 KiB value or delete without value", i+1)
	}
	return c, nil
}
