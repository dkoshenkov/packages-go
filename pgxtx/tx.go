package pgxtx

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var errRollbackTimeout = errors.New("pgxtx: rollback timeout must be positive")

// Do runs fn in a transaction using the pool's default isolation level.
// The transaction is committed only when fn succeeds. See Value for cleanup.
func Do(ctx context.Context, pool *pgxpool.Pool, rollbackTimeout time.Duration, fn func(pgx.Tx) error) error {
	_, err := Value(ctx, pool, rollbackTimeout, func(tx pgx.Tx) (struct{}, error) {
		return struct{}{}, fn(tx)
	})
	return err
}

// Value returns fn's result only after a successful commit. On any error it
// returns the zero value. fn must close its rows and must not end the transaction.
// On error or panic, rollback uses an independent, positive timeout. A rollback
// failure is joined with the callback error. Panics propagate without recovery.
func Value[T any](ctx context.Context, pool *pgxpool.Pool, rollbackTimeout time.Duration, fn func(pgx.Tx) (T, error)) (value T, err error) {
	var zero T
	if rollbackTimeout <= 0 {
		return zero, errRollbackTimeout
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return zero, err
	}
	finished := false
	defer func() {
		if finished {
			return
		}
		if rollbackErr := rollback(ctx, tx, rollbackTimeout); rollbackErr != nil && !errors.Is(rollbackErr, pgx.ErrTxClosed) {
			err = errors.Join(err, fmt.Errorf("pgxtx: rollback: %w", rollbackErr))
		}
	}()

	value, err = fn(tx)
	if err != nil {
		return zero, err
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	err = tx.Commit(ctx)
	finished = true // pgx closes the transaction even when commit fails.
	if err != nil {
		return zero, err
	}
	return value, nil
}

func rollback(ctx context.Context, tx pgx.Tx, timeout time.Duration) error {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	return tx.Rollback(cleanup)
}
