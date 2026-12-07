package kv

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	p "github.com/reversa-project/reversa/provider"
)

func TestAtomicReceiptAndConcurrentCAS(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "private", "kv.db")
	a, err := Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Open(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	start := make(chan struct{})
	events := make(chan struct {
		m   p.Mutation
		err error
	}, 2)
	var wg sync.WaitGroup
	for i, k := range []*KV{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			token := []string{"one", "two"}[i]
			m := p.Mutation{Key: "setting", Token: token, Desired: p.State{Exists: true, Value: token}}
			<-start
			_, err := k.Mutate(ctx, m)
			events <- struct {
				m   p.Mutation
				err error
			}{m, err}
		}()
	}
	close(start)
	wg.Wait()
	close(events)
	winners, conflicts := 0, 0
	for got := range events {
		if errors.Is(got.err, p.ErrConflict) {
			conflicts++
			continue
		}
		if got.err != nil {
			t.Fatal(got.err)
		}
		winners++
		receipt, found, err := b.Lookup(ctx, got.m)
		if err != nil || !found || receipt.Revision != 1 || receipt.Value != got.m.Desired.Value {
			t.Fatalf("missing atomic receipt: %+v %v %v", receipt, found, err)
		}
		replay, err := b.Mutate(ctx, got.m)
		if err != nil || replay != receipt {
			t.Fatalf("invalid replay: %+v %v", replay, err)
		}
		got.m.Desired.Value = "different"
		if _, err = b.Mutate(ctx, got.m); !errors.Is(err, p.ErrUnknown) {
			t.Fatalf("accepted token reuse: %v", err)
		}
	}
	if winners != 1 || conflicts != 1 {
		t.Fatalf("winners=%d conflicts=%d", winners, conflicts)
	}
}
