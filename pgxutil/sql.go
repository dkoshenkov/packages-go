package pgxutil

import (
	"slices"

	sq "github.com/Masterminds/squirrel"
)

// SQL builds statements with PostgreSQL dollar placeholders.
var SQL = sq.StatementBuilder.PlaceholderFormat(sq.Dollar)

// Param reserves a placeholder for a value supplied to pgx at execution time.
var Param = sq.Expr("?")

// Insert binds one pgx argument per column, in declaration order.
func Insert(table string, columns ...string) sq.InsertBuilder {
	return SQL.Insert(table).
		Columns(columns...).
		Values(slices.Repeat([]any{Param}, len(columns))...)
}

// StaticSQL builds only the statement at package initialization.
// All per-call values must be passed directly to pgx.
func StaticSQL(q sq.Sqlizer) string {
	query, args, err := q.ToSql()
	if err != nil {
		panic(err)
	}

	if len(args) != 0 {
		panic("static SQL must not capture arguments")
	}

	return query
}
