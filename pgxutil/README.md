# pgxutil

Функции `One[T]` и `Many[T]` принимают оба результата `Query` от пула, соединения
или транзакции pgx. Столбцы сопоставляются с экспортируемыми полями структуры
по порядку. Функции закрывают строки и возвращают ошибки запроса и сканирования.

```go
type Item struct {
    ID   int64
    Name string
}

item, err := pgxutil.One[Item](pool.Query(ctx, "SELECT id, name FROM items WHERE id=$1", id))
items, err := pgxutil.Many[Item](pool.Query(ctx, "SELECT id, name FROM items ORDER BY id"))
```

`One` берёт первую строку. При пустой выборке он возвращает `pgx.ErrNoRows`,
а `Many` возвращает пустой срез. Тип `ISOTimestamp` читает обязательный
`timestamptz` как строку UTC в формате RFC3339Nano и отклоняет NULL.

## Подготовка SQL

`SQL` настраивает Squirrel на параметры PostgreSQL. `Param` оставляет место
для аргумента, а `Insert` создаёт по одному параметру на столбец.

```go
var insertSQL = pgxutil.StaticSQL(
    pgxutil.Insert("items", "name", "price").Suffix("RETURNING id"),
)
```

Используй `StaticSQL` при инициализации пакета. Ошибка построения запроса или
захваченные аргументы вызывают панику. Имена таблиц и столбцов задавай в коде.
Передавай значения в pgx во время выполнения, например
`pool.QueryRow(ctx, insertSQL, name, price).Scan(&id)`.

Для проверки на PostgreSQL задай `PGXUTIL_TEST_DATABASE_URL` и выполни
`go test -count=1 ./pgxutil`. Тест выполняет только запросы SELECT.
