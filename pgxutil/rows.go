// Package pgxutil builds PostgreSQL statements and reads typed pgx query results.
package pgxutil

import "github.com/jackc/pgx/v5"

// One reads the first row of a Query result, matching QueryRow's no-row semantics.
// SELECT or RETURNING columns must follow the exported fields of T in order.
func One[T any](rows pgx.Rows, err error) (T, error) {
	if err != nil {
		var zero T
		return zero, err
	}

	return pgx.CollectOneRow(rows, pgx.RowToStructByPos[T])
}

// Many reads all rows in order and returns an empty slice for an empty result.
// As with One, columns must follow the exported fields of T in order.
func Many[T any](rows pgx.Rows, err error) ([]T, error) {
	if err != nil {
		return nil, err
	}

	return pgx.CollectRows(rows, pgx.RowToStructByPos[T])
}
