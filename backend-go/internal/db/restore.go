package db

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/mattn/go-sqlite3"
)

// Restore puts a backup back into the database of url: the file src, or what in has when src is "-". The backup is
// checked as a whole first, then copied in one transaction (SQLite's online-backup API) into the database's own file,
// which so keeps its owner. After an error the database is as it was. The server should be stopped.
func Restore(url, src string, in io.Reader) error {
	if _, err := fileOf(url); err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	if src != "-" {
		f, err := os.Open(src)
		if err != nil {
			return fmt.Errorf("restore: %w", err)
		}
		defer f.Close()
		in = f
	}
	tmp, err := os.MkdirTemp("", ".hub-restore-")
	if err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	defer os.RemoveAll(tmp)
	copyPath := filepath.Join(tmp, "hub.db")
	if err := save(copyPath, in); err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	if err := check(copyPath); err != nil {
		return fmt.Errorf("restore: the backup can't be used: %w", err)
	}
	if err := copyInto(url, copyPath); err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	return nil
}

func save(path string, in io.Reader) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, in)
	return errors.Join(err, f.Close())
}

// check tells whether the file is a whole SQLite database of a backend with Alembic's version table.
func check(path string) error {
	magic := []byte("SQLite format 3\x00")
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, len(magic))
	// Too short a file is none either
	if _, err := io.ReadFull(f, head); err != nil || !bytes.Equal(head, magic) {
		return errors.New("not an SQLite database")
	}
	conn, err := sql.Open("sqlite3", "file:"+path+"?mode=ro")
	if err != nil {
		return err
	}
	defer conn.Close()
	var found string
	if err := conn.QueryRow("PRAGMA quick_check(1)").Scan(&found); err != nil {
		return err
	}
	if found != "ok" {
		return fmt.Errorf("damaged: %s", found)
	}
	var versioned int
	err = conn.QueryRow("SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'alembic_version'").Scan(&versioned)
	if err != nil {
		return err
	}
	if versioned == 0 {
		return errors.New("no table alembic_version: not a hub database")
	}
	return nil
}

// copyInto replaces the content of url's database by that of the file.
func copyInto(url, path string) error {
	src, err := sql.Open("sqlite3", "file:"+path+"?mode=ro")
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := Open(url)
	if err != nil {
		return err
	}
	defer dst.Close()
	return withDriver(src, func(from *sqlite3.SQLiteConn) error {
		return withDriver(dst, func(to *sqlite3.SQLiteConn) error {
			backup, err := to.Backup("main", from, "main")
			if err != nil {
				return err
			}
			// All pages in one step: one transaction, which Finish rolls back unless it is done
			done, err := backup.Step(-1)
			if err == nil && !done {
				err = errors.New("the database is in use")
			}
			return errors.Join(err, backup.Finish())
		})
	})
}

// withDriver gives fn the driver's own connection, which has SQLite's online-backup API.
func withDriver(db *sql.DB, fn func(*sqlite3.SQLiteConn) error) error {
	conn, err := db.Conn(context.Background())
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(driver any) error { return fn(driver.(*sqlite3.SQLiteConn)) })
}
