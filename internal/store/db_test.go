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
