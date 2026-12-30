# ptr

`ptr.Or(value, fallback)` возвращает значение по указателю или `fallback` при
`nil`. Указатель на ноль, пустую строку или `false` сохраняет переданное значение.

```go
limit := ptr.Or(request.Limit, 20)
```
