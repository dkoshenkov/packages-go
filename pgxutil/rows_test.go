package pgxutil

import (
	"errors"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestQueryError(t *testing.T) {
	failure := errors.New("query failed")
	if _, err := One[struct{}](nil, failure); !errors.Is(err, failure) {
		t.Fatalf("One returned %v, want query error", err)
	}

	if rows, err := Many[struct{}](nil, failure); rows != nil || !errors.Is(err, failure) {
		t.Fatalf("Many returned %v, %v, want nil and query error", rows, err)
	}
}

func TestRows(t *testing.T) {
	dsn := os.Getenv("PGXUTIL_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set PGXUTIL_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}

	ctx := t.Context()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(ctx); err != nil {
			t.Errorf("close connection: %v", err)
		}
	}()

	type row struct {
		ID    int
		Label string
	}

	const query = "SELECT n, n::text AS label FROM generate_series(1, 2) n ORDER BY n DESC"
	want := []row{{2, "2"}, {1, "1"}}
	first, err := One[row](conn.Query(ctx, query))
	if err != nil || first != want[0] {
		t.Fatalf("One returned %+v, %v, want %+v", first, err, want[0])
	}

	all, err := Many[row](conn.Query(ctx, query))
	if err != nil || !slices.Equal(all, want) {
		t.Fatalf("Many returned %+v, %v, want %+v", all, err, want)
	}

	const empty = query + " LIMIT 0"
	if _, err := One[row](conn.Query(ctx, empty)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("One returned %v, want ErrNoRows", err)
	}

	if got, err := Many[row](conn.Query(ctx, empty)); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("Many returned %#v, %v, want empty slice", got, err)
	}

	const invalid = "SELECT 'invalid'::text, 'label'::text"
	if _, err := One[row](conn.Query(ctx, invalid)); err == nil {
		t.Fatal("One accepted text for an integer field")
	}

	if _, err := Many[row](conn.Query(ctx, invalid)); err == nil {
		t.Fatal("Many accepted text for an integer field")
	}

	if err := conn.Ping(ctx); err != nil {
		t.Fatalf("connection unavailable after scan error: %v", err)
	}
}
