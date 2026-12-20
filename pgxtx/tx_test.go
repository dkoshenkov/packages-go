package pgxtx_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/dkoshenkov/packages-go/pgxtx"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestWriteRequiresPositiveRollbackTimeout(t *testing.T) {
	for _, timeout := range []time.Duration{0, -time.Second} {
		if err := pgxtx.Do(t.Context(), nil, timeout, nil); err == nil {
			t.Fatal("Do accepted", timeout)
		}
		if got, err := pgxtx.Value[int](t.Context(), nil, timeout, nil); got != 0 || err == nil {
			t.Fatal("Value accepted", timeout)
		}
	}
}

func writePool(t *testing.T) (*pgxpool.Pool, *rollbackDeadline) {
	t.Helper()
	dsn := os.Getenv("PGXTX_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set PGXTX_TEST_DATABASE_URL to a disposable PostgreSQL database")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	trace := new(rollbackDeadline)
	cfg.ConnConfig.Tracer = trace
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool, trace
}

func TestPostgresWriteCommit(t *testing.T) {
	pool, _ := writePool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := pgxtx.Do(ctx, pool, time.Second, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "CREATE TEMP TABLE items (id int UNIQUE DEFERRABLE INITIALLY DEFERRED)")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	insert := func(tx pgx.Tx) (int, error) {
		var id int
		err := tx.QueryRow(ctx, "INSERT INTO items VALUES (42) RETURNING id").Scan(&id)
		return id, err
	}
	if got, err := pgxtx.Value(ctx, pool, time.Second, insert); got != 42 || err != nil {
		t.Fatal(got, err)
	}

	// The duplicate passes INSERT and fails only at COMMIT.
	calls := 0
	got, err := pgxtx.Value(ctx, pool, time.Second, func(tx pgx.Tx) (int, error) {
		calls++
		id, err := insert(tx)
		if id != 42 || err != nil {
			t.Fatal("unexpected insert failure", id, err)
		}
		return id, nil
	})
	var pgErr *pgconn.PgError
	if calls != 1 || got != 0 || !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatal("commit", calls, got, err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM items").Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestPostgresWriteRollback(t *testing.T) {
	pool, trace := writePool(t)
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	if _, err := pool.Exec(ctx, "CREATE TEMP TABLE items (id int)"); err != nil {
		t.Fatal(err)
	}
	insert := func(tx pgx.Tx) {
		t.Helper()
		if _, err := tx.Exec(ctx, "INSERT INTO items VALUES (1)"); err != nil {
			t.Fatal(err)
		}
	}

	original := errors.New("invalid item")
	got, err := pgxtx.Value(ctx, pool, time.Second, func(tx pgx.Tx) (int, error) {
		insert(tx)
		return 42, original
	})
	if got != 0 || !errors.Is(err, original) {
		t.Fatal("callback", got, err)
	}

	request, cancel := context.WithCancel(ctx)
	defer cancel()
	const budget = 500 * time.Millisecond
	var returned time.Time
	err = pgxtx.Do(request, pool, budget, func(tx pgx.Tx) error {
		insert(tx)
		cancel()
		returned = time.Now()
		return nil
	})
	if !errors.Is(err, context.Canceled) || trace.canceled || trace.expires.Before(returned.Add(budget)) || trace.expires.After(time.Now().Add(budget)) {
		t.Fatal("canceled request", err, trace)
	}
	err = pgxtx.Do(request, pool, time.Second, func(pgx.Tx) error {
		t.Fatal("callback after begin failure")
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal("begin", err)
	}

	func() {
		defer func() {
			if recovered := recover(); recovered != original {
				t.Fatal("panic", recovered)
			}
		}()
		if err := pgxtx.Do(ctx, pool, time.Second, func(tx pgx.Tx) error {
			insert(tx)
			panic(original)
		}); err != nil {
			t.Fatal(err)
		}
	}()

	// The temporary table is visible only if the same connection was released.
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM items").Scan(&count); err != nil || count != 0 {
		t.Fatal("rollback", count, err)
	}
}

func TestPostgresWriteKeepsBothErrors(t *testing.T) {
	pool, _ := writePool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	original := errors.New("invalid item")
	got, err := pgxtx.Value(ctx, pool, time.Second, func(tx pgx.Tx) (int, error) {
		if err := tx.Conn().Close(ctx); err != nil {
			t.Fatal(err)
		}
		return 42, original
	})
	var joined interface{ Unwrap() []error }
	if got != 0 || !errors.Is(err, original) || !errors.As(err, &joined) || len(joined.Unwrap()) != 2 {
		t.Fatal(got, err)
	}
	if err := pool.Ping(ctx); err != nil {
		t.Fatal("pool did not replace closed connection", err)
	}
}
