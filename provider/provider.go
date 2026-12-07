// Package provider defines the versioned execution contract.
package provider

import (
	"context"
	"errors"
)

type Reversibility string

const (
	Reversible   Reversibility = "reversible"
	Conditional  Reversibility = "conditional"
	Irreversible Reversibility = "irreversible"
)

type State struct {
	Revision int64  `json:"revision"`
	Exists   bool   `json:"exists"`
	Value    string `json:"value,omitempty"`
}
type Change struct {
	Key           string        `json:"key"`
	Before        State         `json:"before"`
	Desired       State         `json:"desired"`
	Reversibility Reversibility `json:"reversibility"`
}
type Mutation struct {
	Token, Key        string
	Expected, Desired State
}

var (
	ErrConflict  = errors.New("target revision changed")
	ErrRetryable = errors.New("temporary failure with no mutation")
	ErrUnknown   = errors.New("effect cannot be determined")
)

// Provider must make Mutation atomic relative to Expected, and record the effect
// and token atomically. Lookup returns found=false only when it can prove the
// token has not committed; an asynchronous backend must return ErrUnknown instead.
type Provider interface {
	Identity(context.Context) (string, error)
	Observe(context.Context, string) (State, error)
	Plan(context.Context, string, State) (Change, error)
	Mutate(context.Context, Mutation) (State, error)
	Lookup(context.Context, Mutation) (State, bool, error)
}
