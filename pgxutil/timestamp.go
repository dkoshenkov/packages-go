package pgxutil

import (
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

// ISOTimestamp scans a non-null timestamptz as UTC in RFC3339Nano format.
type ISOTimestamp string

func (v *ISOTimestamp) ScanTimestamptz(t pgtype.Timestamptz) error {
	if !t.Valid {
		return fmt.Errorf("unexpected null timestamp")
	}

	*v = ISOTimestamp(t.Time.UTC().Format(time.RFC3339Nano))

	return nil
}
