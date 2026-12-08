package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProtectStateAndRejectWrongSchema(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "work", "a.sqlite")
	db, e := Open(path, true)
	if e != nil {
		t.Fatal(e)
	}
	if e = Migrate(db, "CREATE TABLE dummy(k TEXT);", 42); e != nil {
		t.Fatal(e)
	}
	if e = Migrate(db, "", 99); e == nil {
		t.Fatal("accepted a different application id")
	}
	db.Close()
	for _, q := range []string{path, filepath.Dir(path)} {
		s, e := os.Stat(q)
		if e != nil || s.Mode().Perm()&0077 != 0 {
			t.Fatalf("insecure mode: %v (%v)", s, e)
		}
	}
	link := filepath.Join(filepath.Dir(path), "link.sqlite")
	if e = os.Symlink(path, link); e != nil {
		t.Fatal(e)
	}
	if x, e := Open(link, false); e == nil {
		x.Close()
		t.Fatal("accepted symlink")
	}
	if e = os.Chmod(path, 0644); e != nil {
		t.Fatal(e)
	}
	if x, e := Open(path, false); e == nil {
		x.Close()
		t.Fatal("accepted public database")
	}
}

func TestMigrateLeavesAnExistingUnrelatedDatabaseUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "existing.sqlite")
	db, err := Open(path, true)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec("CREATE TABLE inventory(item TEXT); INSERT INTO inventory VALUES ('example')"); err != nil {
		t.Fatal(err)
	}
	pragmas := []string{"PRAGMA application_id", "PRAGMA user_version", "PRAGMA journal_mode"}
	var before []string
	for _, query := range pragmas {
		var value string
		if err := db.QueryRow(query).Scan(&value); err != nil {
			t.Fatal(err)
		}
		before = append(before, value)
	}
	if err := Migrate(db, "CREATE TABLE reversa_data(id INTEGER);", 42); err == nil {
		t.Fatal("initialized an unrelated database")
	}
	for i, query := range pragmas {
		var value string
		if err := db.QueryRow(query).Scan(&value); err != nil || value != before[i] {
			t.Fatalf("%s changed: %q, want %q (%v)", query, value, before[i], err)
		}
	}
	var rows int
	if err := db.QueryRow("SELECT count(*) FROM sqlite_schema").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("schema has %d entries, want 1 (%v)", rows, err)
	}
	var item string
	if err := db.QueryRow("SELECT item FROM inventory").Scan(&item); err != nil || item != "example" {
		t.Fatalf("original data changed: %q (%v)", item, err)
	}
}
