//go:build !goexperiment.jsonv2

package httpx

import (
	"bufio"
	"encoding/json"
)

func decodeRequestJSON(body *bufio.Reader, dst any, opts DecodeOptions) error {
	return decodeLegacyJSON(body, dst, opts)
}

func decodeBorrowedRawJSON(body *bufio.Reader, opts DecodeOptions, consume func([]byte)) error {
	var raw json.RawMessage
	if err := decodeLegacyJSON(body, &raw, opts); err != nil {
		return err
	}
	consume(raw)
	return nil
}
