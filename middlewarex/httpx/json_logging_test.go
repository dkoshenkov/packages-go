package httpx

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dkoshenkov/packages-go/middlewarex"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

func TestJSONRequestLoggerLookup(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"context", "generic", "absent", "disabled"} {
		for _, tc := range []struct {
			name, body, finishLevel string
			status                  int
		}{
			{"success", `{"name":"alice"}`, "info", http.StatusNoContent},
			{"decode-error", `{"name":`, "error", http.StatusBadRequest},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				var output bytes.Buffer
				var lookupsAtEvent []int
				request := httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(tc.body))
				request.Header.Set("X-Request-ID", "rid-log")
				ctx := &loggerLookupContext{Context: request.Context()}
				active := zerolog.New(&output).Hook(zerolog.HookFunc(func(_ *zerolog.Event, _ zerolog.Level, _ string) {
					lookupsAtEvent = append(lookupsAtEvent, ctx.lookups)
				}))
				if mode != "absent" {
					ctx.Context = active.WithContext(ctx.Context)
				}
				if mode == "disabled" {
					ctx.Context = active.Level(zerolog.Disabled).WithContext(ctx.Context)
				}
				// Capture zerolog's actual context key through its public lookup.
				zerolog.Ctx(ctx)
				ctx.lookups = 0

				var generic []middlewarex.Event
				runtime := NewRuntime()
				if mode == "generic" {
					runtime.Logger = middlewarex.LoggerFunc(func(_ context.Context, event middlewarex.Event) {
						generic = append(generic, event)
					})
				}
				handler := JSON(func(_ context.Context, _ jsonRequest) (Response[struct{}], error) {
					return NoContent(), nil
				}, WithRuntime[jsonRequest, struct{}](runtime))
				response := httptest.NewRecorder()
				handler.ServeHTTP(response, request.WithContext(ctx))
				require.Equal(t, tc.status, response.Code)

				switch mode {
				case "context":
					require.Equal(t, 2, ctx.lookups)
					require.Equal(t, []int{1, 2}, lookupsAtEvent)
					lines := bytes.Split(bytes.TrimSpace(output.Bytes()), []byte{'\n'})
					require.Len(t, lines, 2)
					for i, line := range lines {
						var event struct {
							Name, Message, Level, Method, Path, Error string
							RequestID                                 string `json:"request_id"`
							Status                                    int
						}
						require.NoError(t, json.Unmarshal(line, &event))
						require.Equal(t, "http", event.Name)
						require.Equal(t, []string{"request started", "request finished"}[i], event.Message)
						require.Equal(t, []string{"info", tc.finishLevel}[i], event.Level)
						require.Equal(t, http.MethodPost, event.Method)
						require.Equal(t, "/items", event.Path)
						require.Equal(t, "rid-log", event.RequestID)
						require.Equal(t, []int{0, tc.status}[i], event.Status)
						require.Equal(t, i == 1 && tc.status == http.StatusBadRequest, event.Error != "")
					}
				case "generic":
					require.Zero(t, ctx.lookups)
					require.Empty(t, output.String())
					require.Len(t, generic, 2)
					require.Equal(t, "request started", generic[0].Message)
					require.Equal(t, "request finished", generic[1].Message)
					require.Equal(t, "info", generic[0].Level)
					require.Equal(t, tc.finishLevel, generic[1].Level)
					require.Equal(t, tc.status, generic[1].Fields["status"])
					require.Equal(t, tc.status == http.StatusBadRequest, generic[1].Err != nil)
				default:
					require.Equal(t, 2, ctx.lookups)
					require.Empty(t, output.String())
					require.Empty(t, lookupsAtEvent)
				}
			})
		}
	}
}

type loggerLookupContext struct {
	context.Context
	key     any
	lookups int
}

func (ctx *loggerLookupContext) Value(key any) any {
	if ctx.key == nil {
		ctx.key = key
	}
	if key == ctx.key {
		ctx.lookups++
	}
	return ctx.Context.Value(key)
}
