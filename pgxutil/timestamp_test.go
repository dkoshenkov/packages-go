package pgxutil

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestISOTimestamp(t *testing.T) {
	var stamp ISOTimestamp
	local := time.Date(2026, 12, 30, 1, 2, 3, 123456789, time.FixedZone("UTC+3", 3*3600))
	if err := stamp.ScanTimestamptz(pgtype.Timestamptz{Time: local, Valid: true}); err != nil {
		t.Fatal(err)
	}

	if stamp != "2026-12-29T22:02:03.123456789Z" {
		t.Fatalf("unexpected UTC timestamp %q", stamp)
	}

	if err := stamp.ScanTimestamptz(pgtype.Timestamptz{}); err == nil {
		t.Fatal("expected an error for NULL")
	}
}
