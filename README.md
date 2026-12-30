# packages-go

Требуется Go **1.27.5** или новее. CI читает версию из `go.mod`.

Набор переиспользуемых Go-пакетов.

## Пакеты

- [pgxutil](./pgxutil/README.md) — чтение строк pgx, время UTC и подготовка SQL через Squirrel.
- [ptr](./ptr/README.md) — значение по умолчанию для указателя.
- [tokens](./tokens/README.md) — создание токенов и их хеширование.
- [pgxtx](./pgxtx/README.md) — транзакции записи и согласованные снимки PostgreSQL через pgxpool.

- `flagx` — typed-обертка над `pflag` с `Default/Validate/OneOf`.
- `configx` — загрузка конфига в struct из `flag > vault > env > yaml`.
- `logx` — обертка над `zerolog` с готовой сервисной конфигурацией.
- `consterr` — простая строковая ошибка-константа.
- `stack` — generic LIFO stack и потокобезопасная реализация.
- `middlewarex` — generic middleware core + `net/http` adapters.
- `passkeys` — experimental WebAuthn RP: ES256/none, регистрация и вход, без привязки к HTTP и БД.

- `sqltx` — выполнение функции в транзакции `database/sql`.

## Документация

- `configx`: [README](./configx/README.md)
- `consterr`: [README](./consterr/README.md)
- `stack`: [README](./stack/README.md)
- `flagx`: [README](./flagx/README.md)
- `logx`: [README](./logx/README.md)
- `middlewarex`: [README](./middlewarex/README.md)
- `passkeys`: [README](./passkeys/README.md), [матрица приёмки](./passkeys/acceptance.md)

- `sqltx`: [README](./sqltx/README.md)

## Выпуск версий

После слияния PR в `main` [Bump Version](.github/workflows/bump-version.yml) проверяет через GitHub API, что коммит из события `push` совпадает с коммитом слияния. На этот коммит публикуется аннотированный тег `vX.Y.Z`. Прямой push и повторный запуск для уже выпущенного коммита пропускаются.

- Отдельное слово `fix` или `fixed` в заголовке PR либо ветка `fixture/*` повышают patch.
- Остальные PR повышают minor и обнуляют patch.
- Для повышения major запусти [Bump Major Version](.github/workflows/bump-major.yml) вручную.

При сбое API повтори запуск Bump Version для нужного коммита.

## Lint

Репозиторий использует строгий `golangci-lint` с конфигом в `.golangci.yml`.

Запуск:

```bash
make lint
```

Нужен актуальный `golangci-lint`, совместимый с `go 1.25`.
При необходимости бинарь можно переопределить так:

```bash
make lint GOLANGCI_LINT=/path/to/golangci-lint
```
