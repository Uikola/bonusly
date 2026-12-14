// Package testutil provides helpers for integration tests.
package testutil

import (
	"context"
	"errors"
	"net/url"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Uikola/bonusly/internal/db"
)

// DSN returns the connection string of the same per-package database DB
// uses, for code that takes a DSN rather than a pool.
func DSN(t testing.TB) string {
	t.Helper()
	name := "bonusly_test_" + callerPackage()
	open(t, name)
	return withDatabase(t, strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")), name)
}

// DB returns a pool to a per-package database with all migrations applied
// and every application table emptied. Each call leaves a clean state, so
// tests inside one package must not run in parallel.
//
// The database bonusly_test_<package> is created on demand from
// TEST_DATABASE_URL, which must be a postgres:// URL whose role may create
// databases; the database named in the URL itself is left untouched.
// The test is skipped when the variable is unset.
func DB(t testing.TB) *pgxpool.Pool {
	t.Helper()
	return open(t, "bonusly_test_"+callerPackage())
}

func open(t testing.TB, name string) *pgxpool.Pool {
	t.Helper()

	base := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if base == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	dsn := withDatabase(t, base, name)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	admin, err := pgx.Connect(ctx, withDatabase(t, base, "postgres"))
	if err != nil {
		t.Fatalf("connect to PostgreSQL: %v", err)
	}
	defer admin.Close(ctx)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil && !isDuplicate(err) {
		t.Fatalf("create test database: %v", err)
	}

	if err := db.Migrate(dsn); err != nil {
		t.Fatalf("migrate test database: %v", err)
	}

	pool, err := db.NewPool(ctx, dsn)
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}
	t.Cleanup(pool.Close)

	rows, err := pool.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version'`)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tables = append(tables, pgx.Identifier{n}.Sanitize())
	}
	rows.Close()
	if len(tables) > 0 {
		if _, err := pool.Exec(ctx, "TRUNCATE "+strings.Join(tables, ", ")); err != nil {
			t.Fatalf("truncate tables: %v", err)
		}
	}
	return pool
}

// callerPackage returns the last path element of the package of the test
// helper that called DB or DSN. It must be called from DB or DSN directly.
func callerPackage() string {
	pcs := make([]uintptr, 1)
	// Frames: 0 runtime.Callers, 1 callerPackage, 2 DB or DSN, 3 the test.
	runtime.Callers(3, pcs)
	full := runtime.FuncForPC(pcs[0]).Name()
	pkg, _, _ := strings.Cut(full[strings.LastIndex(full, "/")+1:], ".")
	return pkg
}

func withDatabase(t testing.TB, base, name string) string {
	t.Helper()
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" {
		t.Fatalf("TEST_DATABASE_URL must be a postgres:// URL")
	}
	u.Path = "/" + name
	return u.String()
}

func isDuplicate(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42P04"
}
