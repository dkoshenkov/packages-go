//go:build goexperiment.jsonv2

package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type rawCachePauseEOF struct {
	started chan struct{}
	resume  <-chan struct{}
	once    sync.Once
}

func (r *rawCachePauseEOF) Read([]byte) (int, error) {
	r.once.Do(func() { close(r.started) })
	<-r.resume
	return 0, io.EOF
}

func TestRawJSONDecoderCacheFull(t *testing.T) {
	decode := JSONDecoder[json.RawMessage](DecodeOptions{RequireObject: true})
	resume := make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	type result struct {
		data json.RawMessage
		err  error
	}
	start := func(input io.Reader) <-chan result {
		done := make(chan result, 1)
		go func() {
			data, err := decode(httptest.NewRequest(http.MethodPost, "/", input))
			done <- result{data, err}
		}()
		return done
	}
	wait := func(done <-chan result, want string) {
		t.Helper()
		select {
		case got := <-done:
			require.NoError(t, got.err)
			require.True(t, string(got.data) == want, "returned raw JSON changed")
		case <-time.After(5 * time.Second):
			t.Fatal("decoder did not complete")
		}
	}

	body := rawDecoderObject(64 << 10)
	pending := make([]<-chan result, len(rawJSONDecoderSlots))
	for i := range pending {
		source := &rawCachePauseEOF{started: make(chan struct{}), resume: resume}
		pending[i] = start(io.MultiReader(strings.NewReader(body), source))
		select {
		case <-source.started:
		case <-time.After(5 * time.Second):
			t.Fatal("decoder did not reach the end of the request")
		}
	}
	for i := range rawJSONDecoderSlots {
		require.Same(t, rawJSONDecoderInUse, rawJSONDecoderSlots[i].Load())
	}
	wait(start(strings.NewReader(body)), body)
	release()
	for _, done := range pending {
		wait(done, body)
	}
	for i := range rawJSONDecoderSlots {
		decoder := rawJSONDecoderSlots[i].Load()
		require.NotNil(t, decoder)
		require.NotSame(t, rawJSONDecoderInUse, decoder)
	}
}

func TestRawJSONDecoderCacheEvictsOversizedTail(t *testing.T) {
	const limit = 1 << 20
	first := rawDecoderObject(64 << 10)
	decode := JSONDecoder[json.RawMessage](DecodeOptions{RequireObject: true})
	for _, tc := range []struct {
		name, tail string
		status     int
	}{
		{"second-object", rawDecoderObject(512 << 10), http.StatusBadRequest},
		{"over-limit-whitespace", strings.Repeat(" ", limit-len(first)+1), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seed := &rawDecoderStream{remaining: first, chunk: 128}
			data, err := decode(httptest.NewRequest(http.MethodPost, "/", seed))
			require.NoError(t, err)
			require.True(t, string(data) == first, "warm-up raw JSON changed")
			cached := rawJSONDecoderSlots[0].Load()
			require.NotNil(t, cached)
			require.LessOrEqual(t, cap(cached.UnreadBuffer()), rawJSONMaxReusedBuffer)

			body := &rawDecoderStream{remaining: first + tc.tail, chunk: 32 << 10}
			req := httptest.NewRequest(http.MethodPost, "/", body)
			req.Body = http.MaxBytesReader(nil, req.Body, limit)
			got, err := decode(req)
			require.Equalf(t, tc.status, DefaultStatusMapper(err), "decode error: %v", err)
			require.True(t, string(got) == first, "first raw JSON changed")
			require.Nil(t, rawJSONDecoderSlots[0].Load(), "oversized decoder was returned to cache")
		})
	}
}

type recordedRawJSONTail []int

func (r *recordedRawJSONTail) Read(p []byte) (int, error) {
	*r = append(*r, len(p))
	if len(*r) == 1 {
		p[0] = ' '
		return 1, io.ErrClosedPipe
	}
	return 0, io.EOF
}

func TestBorrowedRawJSONPreservesTailReadSizes(t *testing.T) {
	const wireSize = 64 << 10
	first := rawDecoderObject(wireSize)
	owned := JSONDecoder[json.RawMessage](DecodeOptions{RequireObject: true})
	var ownedReads recordedRawJSONTail
	req := httptest.NewRequest(http.MethodPost, "/", io.MultiReader(strings.NewReader(first), &ownedReads))
	retained, err := owned(req)
	require.NoError(t, err)
	require.Equal(t, recordedRawJSONTail{wireSize, wireSize - 1}, ownedReads)

	second := strings.Replace(first, "x", "y", 1)
	var borrowedReads recordedRawJSONTail
	req = httptest.NewRequest(http.MethodPost, "/", io.MultiReader(strings.NewReader(second), &borrowedReads))
	err = (DecodeOptions{RequireObject: true}).DecodeBorrowedRawJSON(req, func(value []byte) error {
		require.True(t, string(value) == second, "borrowed value changed")
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, ownedReads, borrowedReads)
	require.True(t, string(retained) == first, "owned RawMessage changed after reusing the decoder")
}

func TestBorrowedRawJSONKeepsValueUntilCallbackReturns(t *testing.T) {
	first := rawDecoderObject(64 << 10)
	second := strings.Replace(first, "x", "y", 1)
	opts := DecodeOptions{RequireObject: true}
	started, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	done := make(chan error, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(first))
		done <- opts.DecodeBorrowedRawJSON(req, func(value []byte) error {
			close(started)
			<-resume
			if string(value) != first {
				return errors.New("borrowed raw JSON changed while its callback was active")
			}
			return nil
		})
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("first callback did not run: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("first callback did not start")
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(second))
	require.NoError(t, opts.DecodeBorrowedRawJSON(req, func(value []byte) error {
		require.True(t, string(value) == second, "second callback did not receive its own value")
		return nil
	}))
	release()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("first callback did not finish")
	}
}
