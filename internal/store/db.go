package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"syscall"

	_ "github.com/mattn/go-sqlite3"
)

// Open accepts files in private directories owned and controlled by the operator.
// Group/other access and symlink endpoints are refused. Ancestors must be trusted.
func Open(path string, create bool) (*sql.DB, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("database path must be absolute")
	}
	dir := filepath.Dir(path)
	if create {
		if e := os.MkdirAll(dir, 0700); e != nil {
			return nil, e
		}
	}
	di, e := os.Lstat(dir)
	if e != nil {
		return nil, e
	}
	if !di.IsDir() || di.Mode().Perm()&0077 != 0 || int(di.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return nil, errors.New("database directory must be a non-symlink directory owned by the current user with no group/other access")
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		fi, e := os.Lstat(path + suffix)
		if e != nil {
			if !os.IsNotExist(e) {
				return nil, e
			}
			continue
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !fi.Mode().IsRegular() || !ok || int(st.Uid) != os.Geteuid() || st.Nlink != 1 || fi.Mode().Perm()&0077 != 0 {
			return nil, fmt.Errorf("insecure database or sidecar: %s", filepath.Base(path+suffix))
		}
	}
	if create {
		f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e == nil {
			if e = f.Close(); e != nil {
				return nil, e
			}
		} else if !os.IsExist(e) {
			return nil, e
		}
	}
	u := url.URL{Scheme: "file", Path: path}
	q := u.Query()
	q.Set("mode", "rw")
	q.Set("_busy_timeout", "3000")
	q.Set("_foreign_keys", "on")
	q.Set("_synchronous", "FULL")
	q.Set("_txlock", "immediate")
	u.RawQuery = q.Encode()
	db, e := sql.Open("sqlite3", u.String())
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(1)
	if e = db.Ping(); e != nil {
		db.Close()
		return nil, e
	}
	return db, nil
}
func Migrate(db *sql.DB, schema string, appID int) error {
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var n, id int
	if e = tx.QueryRow("PRAGMA user_version").Scan(&n); e != nil {
		return e
	}
	if e = tx.QueryRow("PRAGMA application_id").Scan(&id); e != nil {
		return e
	}
	if (id != 0 && id != appID) || (n != 0 && id != appID) || n > 1 {
		return errors.New("incompatible SQLite database")
	}
	if n == 0 {
		var items int
		if e = tx.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%'").Scan(&items); e != nil {
			return e
		}
		if items != 0 {
			return errors.New("refusing to initialize a nonempty SQLite database")
		}
		if _, e = tx.Exec(schema); e != nil {
			return e
		}
		if _, e = tx.Exec(fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=1;", appID)); e != nil {
			return e
		}
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	var mode string
	if e = db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode); e != nil {
		return e
	}
	if mode != "wal" {
		return errors.New("WAL mode could not be enabled")
	}
	return nil
}
func Lock(path string) (func(), error) {
	fd, e := syscall.Open(path, syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(fd), path)
	var entry syscall.Stat_t
	if e = syscall.Fstat(fd, &entry); e != nil || entry.Mode&syscall.S_IFMT != syscall.S_IFREG || entry.Mode&0077 != 0 || int(entry.Uid) != os.Geteuid() || entry.Nlink != 1 {
		f.Close()
		return nil, errors.New("insecure execution lock")
	}
	if e = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("another execution command holds the state lock")
	}
	return func() { f.Close() }, nil
}
