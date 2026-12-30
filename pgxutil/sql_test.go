package pgxutil

import (
	"testing"

	sq "github.com/Masterminds/squirrel"
)

func TestStaticSQL(t *testing.T) {
	insert := Insert("items", "name", "price").Suffix("RETURNING id")
	const wantInsert = "INSERT INTO items (name,price) VALUES ($1,$2) RETURNING id"
	if got := StaticSQL(insert); got != wantInsert {
		t.Fatalf("got %q, want %q", got, wantInsert)
	}

	update := SQL.Update("items").Set("name", Param).Where("id = ?")
	const wantUpdate = "UPDATE items SET name = $1 WHERE id = $2"
	if got := StaticSQL(update); got != wantUpdate {
		t.Fatalf("got %q, want %q", got, wantUpdate)
	}
}

func TestStaticSQLRejectsInvalidStatements(t *testing.T) {
	for name, query := range map[string]sq.Sqlizer{
		"missing columns":   SQL.Select().From("items"),
		"captured argument": SQL.Select("name").From("items").Where("id = ?", 1),
	} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("expected StaticSQL to panic")
				}
			}()

			StaticSQL(query)
		})
	}
}
