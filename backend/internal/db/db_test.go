package db_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/frankandreas/family-hub/backend/internal/db"
	"github.com/frankandreas/family-hub/backend/internal/db/q"
)

func url(dir string) string { return "sqlite:///" + filepath.Join(dir, "data", "hub.db") }

// opened is an empty database in a folder that does not exist yet.
func opened(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := db.Open(url(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// migrated is a database after db.Setup.
func migrated(t *testing.T) *sql.DB {
	t.Helper()
	conn := opened(t)
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	return conn
}

func exec(t *testing.T, conn *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := conn.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// person adds a parent of this name, created at the time given (a stored text or a db.Time).
func person(t *testing.T, conn *sql.DB, name string, created any) {
	t.Helper()
	exec(t, conn, `INSERT INTO people (name, name_key, pin_hash, role, active, failed_logins, lockouts, token_version, created_at)
		VALUES (?, ?, 'x', 'PARENT', 1, 0, 0, 0, ?)`, name, strings.ToLower(name), created)
}

func count(t *testing.T, conn *sql.DB, table string) (n int) {
	t.Helper()
	if err := conn.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// normalised is the schema in the format of schema_0010.sql: "type|name|tbl_name|sql" per row of
// sqlite_master (no sqlite_% internals), sorted by type and name, whitespace collapsed, then the version. The
// file was written from a database Alembic had made: it is what existing databases have.
func normalised(t *testing.T, conn *sql.DB) string {
	t.Helper()
	rows, err := conn.Query(`SELECT type, name, tbl_name, sql FROM sqlite_master
		WHERE name NOT LIKE 'sqlite\_%' ESCAPE '\' AND sql IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row struct{ typ, name, line string }
	var all []row
	for rows.Next() {
		var typ, name, tbl, stmt string
		if err := rows.Scan(&typ, &name, &tbl, &stmt); err != nil {
			t.Fatal(err)
		}
		all = append(all, row{typ, name, fmt.Sprintf("%s|%s|%s|%s", typ, name, tbl, strings.Join(strings.Fields(stmt), " "))})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].typ != all[j].typ {
			return all[i].typ < all[j].typ
		}
		return all[i].name < all[j].name
	})
	var out strings.Builder
	for _, r := range all {
		out.WriteString(r.line + "\n")
	}
	var version string
	if err := conn.QueryRow("SELECT version_num FROM alembic_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	return out.String() + "alembic_version|" + version + "\n"
}

func TestSetupCreatesTheSchemaOfExistingDatabases(t *testing.T) {
	want, err := os.ReadFile("schema_0010.sql")
	if err != nil {
		t.Fatal(err)
	}
	conn := migrated(t)
	// What this backend has added since (added.sql)
	exec(t, conn, "DROP TABLE wall_today")
	if got := normalised(t, conn); got != string(want) {
		t.Errorf("schema differs from schema_0010.sql\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestFreshDatabaseUpgradesToHead(t *testing.T) {
	conn := migrated(t)
	for _, table := range []string{"people", "tiles", "alembic_version"} {
		var name string
		if err := conn.QueryRow("SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&name); err != nil {
			t.Errorf("table %s: %v", table, err)
		}
	}
	var version string
	if err := conn.QueryRow("SELECT version_num FROM alembic_version").Scan(&version); err != nil || version != "0010" {
		t.Errorf("version = %q, %v; want 0010", version, err)
	}
	versions, err := q.New(conn).AlembicVersion(t.Context())
	if err != nil || len(versions) != 1 || versions[0] != "0010" {
		t.Errorf("q.AlembicVersion = %v, %v; want [0010]", versions, err)
	}
}

func TestOpenCreatesTheFolderAndSerialisesWrites(t *testing.T) {
	dir := t.TempDir()
	conn, err := db.Open(url(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.Ping(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "data", "hub.db")); err != nil {
		t.Error(err)
	}
	if n := conn.Stats().MaxOpenConnections; n != 1 {
		t.Errorf("MaxOpenConnections = %d, want 1", n)
	}
	var fk int
	if err := conn.QueryRow("PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
		t.Errorf("foreign_keys = %d, %v; want 1", fk, err)
	}
	var mode string
	if err := conn.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "delete" {
		t.Errorf("journal_mode = %q, %v; want delete (no WAL)", mode, err)
	}
}

func TestOpenRefusesOtherUrls(t *testing.T) {
	for _, u := range []string{"postgresql://x/y", "data/hub.db", ""} {
		if conn, err := db.Open(u); err == nil {
			conn.Close()
			t.Errorf("Open(%q) succeeded", u)
		}
	}
}

func TestSetupIsIdempotent(t *testing.T) {
	conn := migrated(t)
	person(t, conn, "Lena", "2026-10-30 12:00:00.000000")
	if err := db.Setup(conn); err != nil { // a second start must not fail
		t.Fatal(err)
	}
	if n := count(t, conn, "people"); n != 1 {
		t.Errorf("people = %d after the second Setup, want 1", n)
	}
}

func TestSetupRefusesOtherVersions(t *testing.T) {
	for _, version := range []string{"0009", "0011"} {
		t.Run(version, func(t *testing.T) {
			conn := migrated(t)
			exec(t, conn, "UPDATE alembic_version SET version_num = ?", version)
			err := db.Setup(conn)
			if err == nil || !strings.Contains(err.Error(), version) {
				t.Errorf("Setup error = %v, want one naming %s", err, version)
			}
		})
	}
}

func TestSetupRefusesAnUnversionedDatabase(t *testing.T) {
	conn := opened(t)
	exec(t, conn, "CREATE TABLE people (id INTEGER)")
	if err := db.Setup(conn); err == nil {
		t.Error("Setup accepted a database without alembic_version")
	}
}

var (
	namedUnique = regexp.MustCompile(`(?i)\bCONSTRAINT\s+\w+\s+UNIQUE\b`)
	anyUnique   = regexp.MustCompile(`(?i)\bUNIQUE\b`)
)

// unnamedUnique tells whether a CREATE TABLE has a unique constraint without a name, of the table or of a column.
func unnamedUnique(stmt string) bool {
	return anyUnique.MatchString(namedUnique.ReplaceAllString(stmt, ""))
}

func TestConstraintsAreNamed(t *testing.T) {
	for stmt, want := range map[string]bool{
		"CREATE TABLE t (email VARCHAR UNIQUE)":                                          true,
		"CREATE TABLE t (email VARCHAR(254) NOT NULL UNIQUE, id INTEGER)":                true,
		"CREATE TABLE t (email VARCHAR, UNIQUE (email))":                                 true,
		"CREATE TABLE t (a INT, b INT, CONSTRAINT uq_t_a UNIQUE (a), UNIQUE (b))":        true,
		"CREATE TABLE t (email VARCHAR, \n\tCONSTRAINT uq_t_email UNIQUE (email)\n)":     false,
		"CREATE TABLE t (email VARCHAR CONSTRAINT uq_t_email UNIQUE, unique_id INTEGER)": false,
	} {
		if got := unnamedUnique(stmt); got != want {
			t.Errorf("unnamedUnique(%q) = %v", stmt, got)
		}
	}
	conn := migrated(t)
	rows, err := conn.Query("SELECT name, sql FROM sqlite_master WHERE type = 'table' AND sql IS NOT NULL")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name, stmt string
		if err := rows.Scan(&name, &stmt); err != nil {
			t.Fatal(err)
		}
		if unnamedUnique(stmt) {
			t.Errorf("%s has an unnamed unique constraint", name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// The error ends up in the log: a URL of another kind of database may have a password.
func TestAWrongURLIsNotRepeated(t *testing.T) {
	for _, c := range []struct{ url, scheme string }{
		{"postgresql://ada:geheim@db.example.ch/hub", "postgresql"},
		{"ada:geheim@db.example.ch://x", ""},
		{"geheim", ""},
	} {
		_, open := db.Open(c.url)
		for what, err := range map[string]error{
			"Open": open, "Backup": db.Backup(c.url, "-", nil), "Restore": db.Restore(c.url, "-", strings.NewReader("")),
		} {
			if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") || !strings.Contains(err.Error(), c.scheme) {
				t.Errorf("%s: %v, want an error naming DATABASE_URL and %q", what, err, c.scheme)
			} else if strings.Contains(err.Error(), "geheim") || strings.Contains(err.Error(), "example") {
				t.Errorf("%s repeats the URL: %v", what, err)
			}
		}
	}
}

// --- db.Time ---

func TestTimeRoundTripsTheStoredFormat(t *testing.T) {
	conn := migrated(t)
	cases := []struct{ stored, written string }{
		{"2026-12-14 10:16:47.123456", "2026-12-14 10:16:47.123456"},
		// The fraction is written even when it is zero, as in all rows there are
		{"2026-12-14 10:16:47", "2026-12-14 10:16:47.000000"},
	}
	for _, c := range cases {
		t.Run(c.stored, func(t *testing.T) {
			exec(t, conn, "DELETE FROM people")
			// Read the stored text, also without a fraction
			person(t, conn, "Lena", c.stored)
			var got db.Time
			if err := conn.QueryRow("SELECT created_at FROM people").Scan(&got); err != nil {
				t.Fatal(err)
			}
			want, _ := time.Parse("2006-01-02 15:04:05.999999", c.stored)
			if !got.Equal(want) || got.Location() != time.UTC {
				t.Errorf("read %v, want %v UTC", got, want)
			}
			// Write it back and see the stored text
			exec(t, conn, "UPDATE people SET created_at = ?", got)
			var text string
			if err := conn.QueryRow("SELECT CAST(created_at AS TEXT) FROM people").Scan(&text); err != nil {
				t.Fatal(err)
			}
			if text != c.written {
				t.Errorf("stored %q, want %q", text, c.written)
			}
		})
	}
}

func TestTimeIsWrittenInUTCAndNullable(t *testing.T) {
	conn := migrated(t)
	zone := time.FixedZone("CET", 3600)
	local := db.Time{Time: time.Date(2026, 12, 14, 11, 16, 47, 5000, zone)} // 10:16:47.000005 UTC
	person(t, conn, "Lena", local)
	var text string
	if err := conn.QueryRow("SELECT CAST(created_at AS TEXT) FROM people").Scan(&text); err != nil {
		t.Fatal(err)
	}
	if text != "2026-12-14 10:16:47.000005" {
		t.Errorf("stored %q", text)
	}

	var locked db.NullTime
	if err := conn.QueryRow("SELECT locked_until FROM people").Scan(&locked); err != nil || locked.Valid {
		t.Errorf("NULL read as %+v, %v", locked, err)
	}
	locked = db.NullTime{V: local, Valid: true}
	exec(t, conn, "UPDATE people SET locked_until = ?", locked)
	var back db.NullTime
	if err := conn.QueryRow("SELECT locked_until FROM people").Scan(&back); err != nil || !back.Valid || !back.V.Equal(local.Time) {
		t.Errorf("read back %+v, %v", back, err)
	}
}

// "sqlite:///" is the right kind of URL: the message must say that the file is missing, not that the kind is wrong.
func TestAURLWithoutAFileIsExplained(t *testing.T) {
	_, opened := db.Open("sqlite:///")
	for what, err := range map[string]error{"open": opened, "backup": db.Backup("sqlite:///", "-", nil), "restore": db.Restore("sqlite:///", "-", nil)} {
		if err == nil || !strings.Contains(err.Error(), "DATABASE_URL names no file after sqlite:///") {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// A database of before gets the added table at the start and keeps what it has; its version stays, so the backend of
// before still takes it after an undone update.
func TestSetupAddsTheAddedTable(t *testing.T) {
	conn := migrated(t)
	exec(t, conn, "DROP TABLE wall_today")
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	exec(t, conn, "INSERT INTO wall_today (id, seconds) VALUES (1, 33)")
	if err := db.Setup(conn); err != nil {
		t.Fatal(err)
	}
	if n := count(t, conn, "wall_today WHERE seconds = 33"); n != 1 {
		t.Errorf("%d rows, want the stored one", n)
	}
	if n := count(t, conn, "alembic_version WHERE version_num = '0010'"); n != 1 {
		t.Error("the version changed")
	}
}
