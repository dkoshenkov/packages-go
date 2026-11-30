package httpx

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"
)

type rawDecoderStream struct {
	remaining string
	chunk     int
}

func (r *rawDecoderStream) Read(p []byte) (int, error) {
	n := copy(p, r.remaining[:min(len(r.remaining), r.chunk)])
	r.remaining = r.remaining[n:]
	if len(r.remaining) == 0 {
		return n, io.EOF
	}
	return n, nil
}

func (*rawDecoderStream) Close() error { return nil }

func BenchmarkJSONDecoderRawMessage(b *testing.B) {
	const wireBytes = 64 << 10
	const children = 5039
	const item = `{"name":"x"}`
	want := `{"value":"ok","children":[` + strings.Repeat(item+",", children-1) + item + `]}`
	body := want + strings.Repeat(" ", wireBytes-len(want))
	template := httptest.NewRequest(http.MethodPost, "/", nil)
	template.Header.Set("Content-Type", "application/json")
	template.ContentLength = -1
	decode := JSONDecoder[json.RawMessage](DecodeOptions{RequireObject: true})

	b.SetBytes(wireBytes)
	b.ReportAllocs()
	var got json.RawMessage
	for b.Loop() {
		req := *template
		req.Body = &rawDecoderStream{remaining: body, chunk: 32 << 10}
		var err error
		got, err = decode(&req)
		if err != nil {
			b.Fatal(err)
		}
	}
	if string(got) != want {
		b.Fatalf("unexpected raw JSON: got %d bytes, want %d", len(got), len(want))
	}
}

func TestJSONDecoderRawMessageExact(t *testing.T) {
	t.Parallel()

	const exactObject = "{ \"\\u0061\": [\"\\ud800\", \"\xff\", 1e400], \"a\": {} }"
	for _, tc := range []struct {
		name, body, want string
		opts             DecodeOptions
		status           int
	}{
		{"object", "\r\n\t " + exactObject + " \t\n", exactObject, DecodeOptions{RequireObject: true, DisallowUnknownFields: true}, 200},
		{"array", " [null, 1, {}] \n", `[null, 1, {}]`, DecodeOptions{}, 200},
		{"scalar", " 1e400 \n", "1e400", DecodeOptions{}, 200},
		{"require-object", `null`, "", DecodeOptions{RequireObject: true}, 400},
		{"empty-allowed", "", "", DecodeOptions{RequireObject: true, AllowEmptyBody: true}, 200},
		{"empty-rejected", "", "", DecodeOptions{RequireObject: true}, 400},
		{"whitespace-is-not-empty", " \t\r\n", "", DecodeOptions{RequireObject: true, AllowEmptyBody: true}, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &rawDecoderStream{remaining: tc.body, chunk: 1}
			req := httptest.NewRequest(http.MethodPost, "/", body)
			got, err := JSONDecoder[json.RawMessage](tc.opts)(req)
			require.Equalf(t, tc.status, DefaultStatusMapper(err), "decode error: %v", err)
			if tc.want == "" {
				require.Nil(t, got)
			} else {
				require.Equal(t, tc.want, string(got))
			}
		})
	}
}

func TestJSONDecoderRawMessageUnderlyingErrors(t *testing.T) {
	t.Parallel()
	const first = `{"value":"ok"}`
	broken := errors.New("body reader failed")
	for _, tc := range []struct {
		name, body string
		disallow   bool
		readErr    error
	}{
		{"first-syntax", " \t" + `{"value":!}`, false, nil},
		{"first-incomplete", `{"value":`, false, nil},
		{"first-read-error", `{"value":`, false, broken},
		{"second-syntax", " \t" + first + " \n  " + `{"value":!}`, false, nil},
		{"second-type", first + ` [1, 2]`, false, nil},
		{"second-incomplete", first + ` {"value":`, false, nil},
		{"second-unknown", first + ` {"unknown":1}`, true, nil},
		{"second-read-error", first + " \n", false, broken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := func(body string) io.Reader {
				reader := strings.NewReader(body)
				if tc.readErr != nil {
					return io.MultiReader(reader, iotest.ErrReader(tc.readErr))
				}
				return reader
			}
			// The RequireObject check consumes leading whitespace before starting the JSON decoder.
			legacy := json.NewDecoder(input(strings.TrimLeft(tc.body, " \t\r\n")))
			if tc.disallow {
				legacy.DisallowUnknownFields()
			}
			var want json.RawMessage
			wantErr := legacy.Decode(&want)
			if wantErr == nil {
				wantErr = legacy.Decode(new(struct{}))
			}
			require.Error(t, wantErr)

			decode := JSONDecoder[json.RawMessage](DecodeOptions{RequireObject: true, DisallowUnknownFields: tc.disallow})
			got, err := decode(httptest.NewRequest(http.MethodPost, "/", input(tc.body)))
			require.Equalf(t, http.StatusBadRequest, DefaultStatusMapper(err), "decode error: %v", err)
			require.Equal(t, want, got)
			// Compare the complete underlying value, including structured error types and offsets.
			require.Equal(t, wantErr, errors.Unwrap(err))
			if tc.readErr != nil {
				require.ErrorIs(t, err, tc.readErr)
			}
		})
	}
}

type rawDecoderTailFault struct {
	data string
	err  error
}

func (r *rawDecoderTailFault) Read(p []byte) (int, error) {
	if r.err == nil {
		return 0, io.EOF
	}
	err := r.err
	r.err = nil
	return copy(p, r.data), err
}

func TestJSONDecoderRawMessageTailReadErrors(t *testing.T) {
	t.Parallel()
	first := rawDecoderObject(64 << 10)
	fault := fmt.Errorf("reading request tail: %w", errors.New("body read failure"))
	const inside = 9 << 10
	for _, tc := range []struct{ name, head, data, tail string }{
		{"tail-with-whitespace", first, " ", ""},
		{"tail-without-data", first, "", ""},
		{"inside-buffered-read", first[:32], first[32:33], first[33:]},
		{"inside-direct-read", first[:inside], first[inside : inside+1], first[inside+1:]},
	} {
		for _, requireObject := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/requireObject=%v", tc.name, requireObject), func(t *testing.T) {
				input := func() io.Reader {
					return io.MultiReader(strings.NewReader(tc.head), &rawDecoderTailFault{tc.data, fault}, strings.NewReader(tc.tail))
				}
				body := bufio.NewReader(input())
				_, err := body.Peek(1)
				require.NoError(t, err)
				legacy := json.NewDecoder(body)
				var want json.RawMessage
				wantErr := legacy.Decode(&want)
				if wantErr == nil {
					wantErr = legacy.Decode(new(struct{}))
				}
				wantStatus := http.StatusBadRequest
				if wantErr == io.EOF {
					wantErr, wantStatus = nil, http.StatusOK
				}
				decode := JSONDecoder[json.RawMessage](DecodeOptions{RequireObject: requireObject})
				req := httptest.NewRequest(http.MethodPost, "/", input())
				req.ContentLength = 1 << 40
				got, err := decode(req)
				require.Equalf(t, wantStatus, DefaultStatusMapper(err), "decode error: %v", err)
				require.Equal(t, wantErr, errors.Unwrap(err))
				require.Truef(t, bytes.Equal(want, got), "got %d decoded bytes, want %d", len(got), len(want))
			})
		}
	}
}

func TestJSONDecoderRawMessageOwnership(t *testing.T) {
	const size = 64 << 10
	const suffix = `"}`
	padding := strings.Repeat("x", size)
	decode := JSONDecoder[json.RawMessage](DecodeOptions{RequireObject: true})
	for parallel := range 8 {
		t.Run(fmt.Sprint(parallel), func(t *testing.T) {
			t.Parallel()
			var retained []json.RawMessage
			var expected []string
			backing := make([]byte, 0, size)
			for i := range 8 {
				prefix := fmt.Sprintf(`{"id":%d,"value":"`, parallel*8+i)
				payload := prefix + padding[:size-len(prefix)-len(suffix)] + suffix
				if i%2 != 0 {
					payload = prefix + "small" + suffix
				}
				backing = append(backing[:0], payload...)
				req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(backing))
				if parallel%2 == 0 {
					req.ContentLength = -1
				}
				data, err := decode(req)
				require.NoError(t, err)
				retained = append(retained, data)
				expected = append(expected, payload)
			}
			clear(backing)
			for i, data := range retained {
				require.Truef(t, string(data) == expected[i], "raw value %d changed after later requests", i)
			}
		})
	}
}

func TestJSONDecoderRawMessageEarlyBadRequest(t *testing.T) {
	for _, tc := range []struct{ name, prefix string }{
		{"first-byte", "!"},
		{"inside-object", `{"value":!`},
		{"inside-object-after-4KiB", `{"padding":"` + strings.Repeat("x", 4<<10) + `","value":!`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			req := httptest.NewRequest(http.MethodPost, "/", reader)
			req.ContentLength = 1 << 40
			req.Body = http.MaxBytesReader(nil, req.Body, 64<<10)
			decoded := make(chan error, 1)
			go func() {
				_, err := JSONDecoder[json.RawMessage](DecodeOptions{RequireObject: true})(req)
				decoded <- err
			}()
			go func() {
				// Keep the stream open after the malformed prefix.
				_, _ = io.WriteString(writer, tc.prefix)
			}()
			select {
			case err := <-decoded:
				require.Equalf(t, http.StatusBadRequest, DefaultStatusMapper(err), "decode error: %v", err)
				if tc.prefix[0] == '{' {
					var syntax *json.SyntaxError
					require.ErrorAs(t, err, &syntax)
					require.Equal(t, int64(len(tc.prefix)), syntax.Offset)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("decoder waited for more body bytes after seeing malformed JSON")
			}
		})
	}
}

func TestJSONDecoderRawMessageLimit(t *testing.T) {
	t.Parallel()
	decode := JSONDecoder[json.RawMessage](DecodeOptions{RequireObject: true})
	const first = `{"value":"ok"}`
	for _, limit := range []int{64 << 10, 1 << 20} {
		object := rawDecoderObject(limit)
		longTail := strings.Repeat(" ", limit+1)
		cases := []struct {
			name, body, wantRaw string
			status              int
			early               bool
		}{
			{"exact-first", object, object, 200, false},
			{"over-limit-whitespace-after-first", object + " ", object, 413, false},
			{"over-limit-first", rawDecoderObject(limit + 1), "", 413, false},
			{"first-byte-invalid", "!" + longTail, "", 400, true},
			{"syntax-inside-first", `{"value":!` + longTail, "", 400, true},
			{"complete-second-before-limit", first + ` {}` + longTail, first, 400, true},
			{"complete-second-exact-limit", first + " " + rawDecoderObject(limit-len(first)-1) + " ", first, 400, false},
			{"complete-second-over-limit", first + " " + object, first, 413, false},
			{"malformed-second-before-limit", first + ` {"value":!` + longTail, first, 400, true},
			{"incomplete-second-at-EOF", first + ` {"value":"x`, first, 400, false},
			{"incomplete-second-over-limit", first + ` {"value":"` + longTail, first, 413, false},
			{"invalid-byte-only-over-limit", object + "!", object, 413, false},
		}
		for _, tc := range cases {
			for _, hint := range []struct {
				name  string
				value int64
			}{
				{"known", int64(len(tc.body))}, {"unknown", -1}, {"zero", 0}, {"understated", 2}, {"overstated", 1 << 40},
			} {
				t.Run(fmt.Sprintf("%d/%s/%s", limit, tc.name, hint.name), func(t *testing.T) {
					body := &rawDecoderStream{remaining: tc.body, chunk: 8 << 10}
					req := httptest.NewRequest(http.MethodPost, "/", body)
					req.Body = http.MaxBytesReader(nil, req.Body, int64(limit))
					req.ContentLength = hint.value
					got, err := decode(req)
					require.Equalf(t, tc.status, DefaultStatusMapper(err), "decode error: %v", err)
					require.Truef(t, string(got) == tc.wantRaw, "decoded %d raw bytes, want %d", len(got), len(tc.wantRaw))
					read := len(tc.body) - len(body.remaining)
					require.LessOrEqual(t, read, limit+1)
					if tc.status == http.StatusRequestEntityTooLarge {
						var maxErr *http.MaxBytesError
						require.ErrorAs(t, err, &maxErr)
						require.Equal(t, int64(limit), maxErr.Limit)
						require.Equal(t, limit+1, read)
					}
					if tc.early {
						require.LessOrEqual(t, read, 2*body.chunk)
					}
				})
			}
		}
	}
}

func rawDecoderObject(size int) string {
	const prefix = `{"value":"`
	const suffix = `"}`
	return prefix + strings.Repeat("x", size-len(prefix)-len(suffix)) + suffix
}
