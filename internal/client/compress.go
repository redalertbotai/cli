package client

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/redalertbotai/cli/internal/domain"
)

// compressionMinBytes is the smallest serialized body that is gzip-compressed.
// Smaller bodies are sent as plain JSON to avoid the gzip header overhead.
const compressionMinBytes = 1024

// contentEncodingGzip is the Content-Encoding value used for compressed bodies.
const contentEncodingGzip = "gzip"

// encodedPayload is a serialized analysis request ready to send. body is the
// wire body (plain JSON or gzip bytes), contentEncoding is "" or "gzip", and
// rawChars is the length of the uncompressed JSON, the value checked against
// maxPayloadChars. The buffers live in memory only; they are never written to
// disk or logged.
type encodedPayload struct {
	body            []byte
	contentEncoding string
	rawChars        int
}

// encodePayload serializes batch once and applies the local maxPayloadChars
// check to the uncompressed JSON. An oversized payload returns
// *domain.PayloadTooLargeError with Local set to true, before any network call.
// When compression is enabled and the JSON is at least compressionMinBytes long,
// the body is gzip-compressed at the default level.
func (c *Client) encodePayload(batch domain.AnalysisBatch, meta RequestMeta) (encodedPayload, error) {
	maxChars := meta.MaxPayloadChars
	if maxChars <= 0 {
		maxChars = defaultMaxPayloadChars
	}

	raw, err := json.Marshal(requestFrom(batch, meta))
	if err != nil {
		return encodedPayload{}, fmt.Errorf("encode payload: %w", err)
	}
	if len(raw) > maxChars {
		return encodedPayload{}, &domain.PayloadTooLargeError{Local: true, MaxPayloadChars: maxChars}
	}

	p := encodedPayload{body: raw, rawChars: len(raw)}
	if c.opts.DisableCompression || len(raw) < compressionMinBytes {
		return p, nil
	}

	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.DefaultCompression)
	if err != nil {
		return encodedPayload{}, fmt.Errorf("compress payload: %w", err)
	}
	_, werr := zw.Write(raw)
	cerr := zw.Close()
	if werr != nil || cerr != nil {
		return encodedPayload{}, fmt.Errorf("compress payload: %w", errors.Join(werr, cerr))
	}
	p.body = buf.Bytes()
	p.contentEncoding = contentEncodingGzip
	return p, nil
}
