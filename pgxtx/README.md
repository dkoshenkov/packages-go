# pgxtx

## Запись

`Do` выполняет операцию без результата. `Value` возвращает значение после
успешного `COMMIT`. Обе функции используют уровень изоляции по умолчанию
и вызывают переданную функцию один раз после открытия транзакции.

```go
err := pgxtx.Do(ctx, pool, time.Second, func(tx pgx.Tx) error {
    _, err := tx.Exec(ctx, "DELETE FROM items WHERE expired")
    return err
})

id, err := pgxtx.Value(ctx, pool, time.Second, func(tx pgx.Tx) (int64, error) {
    var id int64
    err := tx.QueryRow(ctx, "INSERT INTO items (name) VALUES ($1) RETURNING id", name).Scan(&id)
    return id, err
})
```

При ошибке функции, отмене контекста до фиксации или панике пакет выполняет
`ROLLBACK` с отдельным положительным таймаутом. Паника продолжает распространяться.
Если откат тоже завершился ошибкой, обе причины доступны через `errors.Is` и
`errors.As`. При любой ошибке, включая ошибку фиксации, `Value` возвращает
нулевое значение. Пакет не повторяет операцию. Внутри функции нужно завершить
запросы и закрыть строки. Управление транзакцией остаётся у пакета.

## Чтение

`ReadSnapshot` выполняет несколько запросов PostgreSQL в одной нативной
транзакции pgx с режимом `READ ONLY REPEATABLE READ`. Подходит, например,
для чтения количества строк и страницы результатов в одном снимке.

```go
names, err := pgxtx.ReadSnapshot(ctx, pool, time.Second, func(tx pgx.Tx) ([]string, error) {
    rows, err := tx.Query(ctx, "SELECT name FROM items ORDER BY name")
    if err != nil {
        return nil, err
    }
    return pgx.CollectRows(rows, pgx.RowTo[string])
})
```

Callback завершает все запросы и закрывает открытые rows до возврата.
Транзакцией владеет пакет. Освобождение через rollback имеет собственный
положительный таймаут и выполняется также при отмене или panic. Значение
возвращается только после успешного освобождения. При любой ошибке возвращается
нулевое значение типа. Если ошибками завершились и callback, и rollback,
вызывающий получает исходную ошибку callback.

## Проверка

Интеграционные тесты создают и удаляют тестовую таблицу. Для проверки на
выделенной базе задайте `PGXTX_TEST_DATABASE_URL` и выполните
`go test -race -count=1 -v ./pgxtx`.
