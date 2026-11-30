//go:build goexperiment.jsonv2

package httpx

import (
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
)

const (
	rawJSONMaxReusedBuffer = 128 << 10
	rawJSONMinCacheValue   = 32 << 10
)

// Four slots bound the reusable decoder buffers and borrowed-tail scratch
// to 512 KiB each. Only the goroutine holding a slot may access its scratch.
type rawJSONDecoderSlot struct {
	atomic.Pointer[jsontext.Decoder]
	probe []byte
}

var rawJSONDecoderSlots [4]rawJSONDecoderSlot
var rawJSONDecoderInUse = new(jsontext.Decoder)

func decodeRequestJSON(body *bufio.Reader, dst any, opts DecodeOptions) error {
	raw, ok := dst.(*json.RawMessage)
	if !ok {
		return decodeLegacyJSON(body, dst, opts)
	}

	return decodeRawJSON(body, opts, raw, nil)
}

func decodeBorrowedRawJSON(body *bufio.Reader, opts DecodeOptions, consume func([]byte)) error {
	return decodeRawJSON(body, opts, nil, consume)
}

func decodeRawJSON(body *bufio.Reader, opts DecodeOptions, raw *json.RawMessage, consume func([]byte)) error {
	input := struct{ io.Reader }{body}
	var decoder *jsontext.Decoder
	var sizing *rawJSONReadSizer
	var slot *rawJSONDecoderSlot
	if canReuseRawJSONDecoder(body) {
		decoder, slot = takeRawJSONDecoder()
		if slot != nil {
			if decoder != nil {
				sizing = &rawJSONReadSizer{body: body, capacity: 64}
				input.Reader = sizing
				decoder.Reset(&input, json.DefaultOptionsV1())
			}
			defer func() { releaseRawJSONDecoder(slot, decoder, sizing) }()
		}
	}
	if decoder == nil {
		decoder = jsontext.NewDecoder(&input, json.DefaultOptionsV1())
	}
	value, err := decoder.ReadValue()
	if err != nil {
		return legacyRawJSONError(decoder, err)
	}

	unread := decoder.UnreadBuffer()
	// ReadValue has buffered the first value and any surrounding bytes from offset zero.
	bufferCapacity := decoder.InputOffset() + int64(cap(unread))
	if slot != nil && bufferCapacity <= rawJSONMaxReusedBuffer && (sizing != nil || len(value) >= rawJSONMinCacheValue) {
		if sizing == nil {
			sizing = &rawJSONReadSizer{body: body, capacity: int(bufferCapacity), storage: int(bufferCapacity)}
			input.Reader = sizing
		}
		sizing.buffered = len(unread)
		sizing.compacting = true
		if consume != nil && body.Buffered() == 0 && len(bytes.Trim(unread, " \t\r\n")) == 0 {
			// A normal tail refill compacts unread bytes and uses the smaller
			// of the decoder's actual and simulated fresh-buffer capacities.
			probeSize := min(int(bufferCapacity), sizing.capacity) - len(unread)
			if cap(slot.probe) < probeSize {
				slot.probe = make([]byte, probeSize)
			}
			probe, err := readRawJSONTailProbe(body, slot.probe[:probeSize])
			switch err {
			case io.EOF:
				consume(value)
				return nil
			case nil:
				sizing.body = io.MultiReader(bytes.NewReader(probe), body)
			default:
				return err
			}
		}
		return finishRawJSON(decoder, opts, value, raw, consume)
	}
	sizing = nil
	input.Reader = body
	if len(bytes.Trim(unread, " \t\r\n")) == 0 {
		probe, err := probeRawJSONTail(body, bufferCapacity-int64(len(unread)))
		if err != nil {
			if consume != nil {
				if err == io.EOF {
					consume(value)
					return nil
				}
				return err
			}
			// A stopped decoder never reuses its buffer. Limit retention when
			// a short value has lots of surrounding whitespace.
			if bufferCapacity > max(4<<10, 3*int64(len(value))) {
				value = bytes.Clone(value)
			}
			*raw = json.RawMessage(value[:len(value):len(value)])
			if err == io.EOF {
				return nil
			}
			return err
		}
		if len(probe) > 0 {
			input.Reader = io.MultiReader(bytes.NewReader(probe), body)
		}
	}

	return finishRawJSON(decoder, opts, value, raw, consume)
}

func finishRawJSON(decoder *jsontext.Decoder, opts DecodeOptions, value []byte, raw *json.RawMessage, consume func([]byte)) error {
	// Keep the first value even if advancing the decoder overwrites it or fails.
	value = bytes.Clone(value)
	if raw != nil {
		*raw = json.RawMessage(value)
	}
	if err := decodeRawJSONTail(decoder, opts); err != nil {
		return err
	}
	if consume != nil {
		consume(value)
	}
	return nil
}

func decodeRawJSONTail(decoder *jsontext.Decoder, opts DecodeOptions) error {
	next, err := decoder.ReadValue()
	if err == io.EOF {
		return nil
	}
	if err != nil {
		return legacyRawJSONError(decoder, err)
	}
	if err := jsonv2.Unmarshal(next, new(struct{}), json.DefaultOptionsV1(), jsonv2.RejectUnknownMembers(opts.DisallowUnknownFields)); err != nil {
		return err
	}
	return errJSONSingleValue
}

func canReuseRawJSONDecoder(body *bufio.Reader) bool {
	buffered := body.Buffered()
	if buffered < 128 {
		return false
	}
	prefix, _ := body.Peek(buffered)
	prefix = bytes.Trim(prefix, " \t\r\n")
	if len(prefix) == 0 {
		return false
	}
	// A complete buffered container is already cheap to decode without copying.
	last := prefix[len(prefix)-1]
	switch prefix[0] {
	case '{':
		return last != '}' || !json.Valid(prefix)
	case '[':
		return last != ']' || !json.Valid(prefix)
	default:
		return false
	}
}

func takeRawJSONDecoder() (*jsontext.Decoder, *rawJSONDecoderSlot) {
	for i := range rawJSONDecoderSlots {
		slot := &rawJSONDecoderSlots[i]
		decoder := slot.Load()
		if decoder != rawJSONDecoderInUse && slot.CompareAndSwap(decoder, rawJSONDecoderInUse) {
			return decoder, slot
		}
	}
	return nil, nil
}

func releaseRawJSONDecoder(slot *rawJSONDecoderSlot, decoder *jsontext.Decoder, sizing *rawJSONReadSizer) {
	if sizing == nil || sizing.storage > rawJSONMaxReusedBuffer {
		slot.probe = nil
		slot.Store(nil)
		return
	}
	decoder.Reset(http.NoBody, json.DefaultOptionsV1())
	slot.Store(decoder)
}

// rawJSONReadSizer keeps the fresh decoder's read sizes even when its buffer
// is reused. This preserves bufio's handling of reads that return n and err.
type rawJSONReadSizer struct {
	body       io.Reader
	capacity   int
	storage    int
	buffered   int
	compacting bool
}

func (r *rawJSONReadSizer) Read(p []byte) (int, error) {
	// A fresh jsontext.Decoder starts with 64 bytes and doubles at 75% full.
	// The first refill after a value compacts the unread bytes before growing.
	r.storage = r.buffered + len(p)
	if !r.compacting && r.buffered >= 3*r.capacity/4 {
		r.capacity *= 2
	}
	n, err := r.body.Read(p[:min(len(p), r.capacity-r.buffered)])
	r.buffered += n
	if n > 0 || err != nil {
		r.compacting = false
	}
	return n, err
}

func probeRawJSONTail(body *bufio.Reader, nextReadSize int64) ([]byte, error) {
	if nextReadSize < int64(body.Size()) || body.Buffered() != 0 {
		_, err := body.Peek(1)
		return nil, err
	}
	// Match the decoder's direct read through bufio. Like jsontext, ignore
	// the read error when the reader returns bytes with it.
	return readRawJSONTailProbe(body, make([]byte, body.Size()))
}

func readRawJSONTailProbe(body *bufio.Reader, buf []byte) ([]byte, error) {
	for {
		n, err := body.Read(buf)
		if n > 0 {
			return buf[:n], nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func legacyRawJSONError(decoder *jsontext.Decoder, err error) error {
	if syntax, ok := err.(*jsontext.SyntacticError); ok {
		if syntax.Err == io.ErrUnexpectedEOF {
			return io.ErrUnexpectedEOF
		}
		if readErr := errors.Unwrap(syntax.Err); readErr != nil {
			return readErr
		}
		// The failed read did not advance the value cursor. Use encoding/json
		// to convert buffered malformed input to its original error type.
		if legacyErr := json.Unmarshal(decoder.UnreadBuffer(), new(json.RawMessage)); legacyErr != nil {
			if syntax, ok := legacyErr.(*json.SyntaxError); ok {
				syntax.Offset += decoder.InputOffset()
			}
			return legacyErr
		}
		return err
	}
	if readErr := errors.Unwrap(err); readErr != nil {
		return readErr
	}
	return err
}
