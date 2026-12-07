// Package kv is a local SQLite configuration provider with CAS and atomic receipts.
package kv

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/reversa-project/reversa/internal/store"
	p "github.com/reversa-project/reversa/provider"
)

type KV struct{ db *sql.DB }

const schema = `
CREATE TABLE metadata(id INTEGER PRIMARY KEY CHECK(id=1), identity TEXT NOT NULL);
CREATE TABLE entries(key TEXT PRIMARY KEY, revision INTEGER NOT NULL CHECK(revision>0), present INTEGER NOT NULL CHECK(present IN (0,1)), value TEXT NOT NULL);
CREATE TABLE receipts(token TEXT PRIMARY KEY, signature TEXT NOT NULL, result BLOB NOT NULL);
INSERT INTO metadata VALUES(1,lower(hex(randomblob(16))));`

func Open(path string, create bool) (*KV, error) {
	db, e := store.Open(path, create)
	if e != nil {
		return nil, e
	}
	if create {
		if e = store.Migrate(db, schema, 0x52564b56); e != nil {
			db.Close()
			return nil, e
		}
	} else {
		var id, n int
		if e = db.QueryRow("PRAGMA application_id").Scan(&id); e == nil {
			e = db.QueryRow("PRAGMA user_version").Scan(&n)
		}
		if e != nil || id != 0x52564b56 || n != 1 {
			db.Close()
			return nil, errors.New("not a compatible sqlite-kv database; initialize it first")
		}
	}
	return &KV{db}, nil
}
func (k *KV) Close() error { return k.db.Close() }
func (k *KV) Identity(c context.Context) (string, error) {
	var s string
	e := k.db.QueryRowContext(c, "SELECT identity FROM metadata WHERE id=1").Scan(&s)
	return s, e
}

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func read(c context.Context, db reader, key string) (p.State, error) {
	var s p.State
	e := db.QueryRowContext(c, "SELECT revision,present,value FROM entries WHERE key=?", key).Scan(&s.Revision, &s.Exists, &s.Value)
	if errors.Is(e, sql.ErrNoRows) {
		e = nil
	}
	return s, e
}
func (k *KV) Observe(c context.Context, key string) (p.State, error) { return read(c, k.db, key) }
func (k *KV) Plan(c context.Context, key string, d p.State) (p.Change, error) {
	s, e := k.Observe(c, key)
	return p.Change{Key: key, Before: s, Desired: d, Reversibility: p.Reversible}, e
}
func signature(m p.Mutation) string {
	b, _ := json.Marshal(m)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func lookup(c context.Context, db reader, m p.Mutation) (p.State, bool, error) {
	var s p.State
	var sig string
	var b []byte
	e := db.QueryRowContext(c, "SELECT signature,result FROM receipts WHERE token=?", m.Token).Scan(&sig, &b)
	if errors.Is(e, sql.ErrNoRows) {
		return s, false, nil
	}
	if e != nil {
		return s, false, e
	}
	if sig != signature(m) {
		return s, false, fmt.Errorf("%w: receipt token reused", p.ErrUnknown)
	}
	e = json.Unmarshal(b, &s)
	return s, e == nil, e
}
func (k *KV) Lookup(c context.Context, m p.Mutation) (p.State, bool, error) {
	return lookup(c, k.db, m)
}
func (k *KV) Mutate(c context.Context, m p.Mutation) (p.State, error) {
	var s p.State
	tx, e := k.db.BeginTx(c, nil)
	if e != nil {
		var se sqlite3.Error
		if errors.As(e, &se) && (se.Code == sqlite3.ErrBusy || se.Code == sqlite3.ErrLocked) {
			return s, p.ErrRetryable
		}
		return s, e
	}
	defer tx.Rollback()
	prev, found, e := lookup(c, tx, m)
	if e != nil || found {
		return prev, e
	}
	prev, e = read(c, tx, m.Key)
	if e != nil {
		return s, e
	}
	if prev != m.Expected || prev.Revision == math.MaxInt64 {
		return s, p.ErrConflict
	}
	s = m.Desired
	s.Revision = prev.Revision + 1
	if !s.Exists {
		s.Value = ""
	}
	if _, e = tx.ExecContext(c, `INSERT INTO entries VALUES(?,?,?,?) ON CONFLICT(key) DO UPDATE SET revision=excluded.revision,present=excluded.present,value=excluded.value`, m.Key, s.Revision, s.Exists, s.Value); e != nil {
		return s, e
	}
	b, _ := json.Marshal(s)
	if _, e = tx.ExecContext(c, "INSERT INTO receipts VALUES(?,?,?)", m.Token, signature(m), b); e != nil {
		return s, e
	}
	return s, tx.Commit()
}
func DirectSet(c context.Context, k *KV, key, value string) error {
	s, e := k.Observe(c, key)
	if e != nil {
		return e
	}
	var id [16]byte
	if _, e = rand.Read(id[:]); e != nil {
		return e
	}
	_, e = k.Mutate(c, p.Mutation{Key: key, Token: "direct-" + hex.EncodeToString(id[:]), Expected: s, Desired: p.State{Exists: true, Value: value}})
	return e
}
