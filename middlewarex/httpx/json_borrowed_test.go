package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDecodeBorrowedRawJSONTail(t *testing.T) {
	first := rawDecoderObject(64 << 10)
	readErr := errors.New("wire fault")
	opts := DecodeOptions{RequireObject: true}
	decodeOwned := JSONDecoder[json.RawMessage](opts)
	for _, tc := range []struct {
		name   string
		reader func() io.Reader
		limit  int64
		status int
		cause  error
	}{
		{"clean", func() io.Reader { return &rawDecoderStream{first + "  ", 32 << 10} }, 1 << 20, 200, nil},
		{"short-reads", func() io.Reader { return &rawDecoderStream{first + "  ", 128} }, 1 << 20, 200, nil},
		{"whitespace-replay", func() io.Reader {
			return &rawDecoderStream{first + strings.Repeat(" ", 96<<10), 32 << 10}
		}, 1 << 20, 200, nil},
		{"second-document", func() io.Reader { return strings.NewReader(first + " {}") }, 1 << 20, 400, nil},
		{"second-malformed", func() io.Reader { return strings.NewReader(first + " !") }, 1 << 20, 400, nil},
		{"limit", func() io.Reader { return strings.NewReader(first + " ") }, 64 << 10, 413, nil},
		{"data-and-error", func() io.Reader {
			return io.MultiReader(strings.NewReader(first), &rawDecoderTailFault{data: " ", err: readErr})
		}, 0, 0, nil}, // The selected encoding/json implementation determines this result.
		{"sticky-data-and-error", func() io.Reader {
			return io.MultiReader(strings.NewReader(first), &rawDecoderTailFault{data: " ", err: readErr})
		}, 1 << 20, 400, readErr},
		{"error", func() io.Reader {
			return io.MultiReader(strings.NewReader(first), &rawDecoderTailFault{err: readErr})
		}, 1 << 20, 400, readErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			newRequest := func() *http.Request {
				req := httptest.NewRequest(http.MethodPost, "/", tc.reader())
				if tc.limit != 0 {
					req.Body = http.MaxBytesReader(nil, req.Body, tc.limit)
				}
				req.ContentLength = -1
				return req
			}
			// Repeat to exercise decoder-cache reuse as well as the first request.
			for range 2 {
				calls := 0
				err := opts.DecodeBorrowedRawJSON(newRequest(), func(data []byte) error {
					calls++
					require.True(t, string(data) == first, "callback did not receive the exact first value")
					return nil
				})
				owned, ownedErr := decodeOwned(newRequest())
				wantStatus := tc.status
				if wantStatus == 0 {
					wantStatus = DefaultStatusMapper(ownedErr)
					if ownedErr != nil {
						require.ErrorIs(t, ownedErr, readErr)
					}
					t.Logf("owned decoder with data and error returned %d: %v", wantStatus, ownedErr)
				}
				require.Equalf(t, wantStatus, DefaultStatusMapper(ownedErr), "owned decode error: %v", ownedErr)
				require.Equalf(t, wantStatus, DefaultStatusMapper(err), "borrowed decode error: %v", err)
				require.Equal(t, errors.Unwrap(ownedErr), errors.Unwrap(err))
				if wantStatus == http.StatusOK {
					require.Equal(t, 1, calls)
					require.True(t, string(owned) == first, "owned decoder did not return the exact first value")
				} else {
					require.Zero(t, calls)
				}
				if tc.cause != nil {
					require.ErrorIs(t, err, tc.cause)
				}
			}
		})
	}
}

func TestDecodeBorrowedRawJSONCallbackError(t *testing.T) {
	want := errors.New("callback failed")
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
	err := (DecodeOptions{}).DecodeBorrowedRawJSON(req, func([]byte) error { return want })
	require.Same(t, want, err)
}

func TestDecodeBorrowedRawJSONAllowedEmptyBody(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", http.NoBody)
	called := false
	opts := DecodeOptions{AllowEmptyBody: true, RequireObject: true}
	err := opts.DecodeBorrowedRawJSON(req, func(value []byte) error {
		called = true
		require.Nil(t, value)
		return nil
	})
	require.NoError(t, err)
	require.True(t, called)
}

func TestDecodeBorrowedRawJSONRejectsMalformedOpenBody(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/", reader)
	req.Body = http.MaxBytesReader(nil, req.Body, 64<<10)
	done := make(chan error, 1)
	go func() {
		done <- (DecodeOptions{RequireObject: true}).DecodeBorrowedRawJSON(req, func([]byte) error {
			return errors.New("callback received malformed body")
		})
	}()
	go func() {
		_, _ = io.WriteString(writer, `{"value":"`+strings.Repeat("x", 8<<10)+"\n")
	}()
	select {
	case err := <-done:
		require.Equalf(t, http.StatusBadRequest, DefaultStatusMapper(err), "decode error: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("decoder requested more data after reading malformed JSON")
	}
}
