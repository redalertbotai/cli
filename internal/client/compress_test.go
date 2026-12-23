package client

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
)

// largeBatch returns a batch whose serialized JSON is well above compressionMinBytes.
func largeBatch(fill int) domain.AnalysisBatch {
	b := testBatch()
	b.Files[0].Content = []byte(strings.Repeat("public class A { int x = 1; }\n", fill))
	return b
}

// gunzip decompresses body and fails the test on any error.
func gunzip(t *testing.T, body []byte) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer func() { _ = zr.Close() }()
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("gzip read: %v", err)
	}
	return out
}

func TestEncodePayloadCompressesAboveThreshold(t *testing.T) {
	c := New(mustURL(t, testBaseURL), testAPIKey, "ua", Options{})
	batch := largeBatch(200)
	p, err := c.encodePayload(batch, testMeta())
	if err != nil {
		t.Fatalf("encodePayload() error = %v", err)
	}
	if p.contentEncoding != "gzip" {
		t.Fatalf("contentEncoding = %q, want gzip", p.contentEncoding)
	}
	if len(p.body) >= p.rawChars {
		t.Fatalf("compressed size %d not smaller than raw %d", len(p.body), p.rawChars)
	}

	want, err := json.Marshal(requestFrom(batch, testMeta()))
	if err != nil {
		t.Fatal(err)
	}
	if got := gunzip(t, p.body); !bytes.Equal(got, want) {
		t.Fatal("decompressed body differs from the serialized JSON")
	}
	if p.rawChars != len(want) {
		t.Fatalf("rawChars = %d, want %d", p.rawChars, len(want))
	}
}

func TestEncodePayloadCompressesSmallBodiesToo(t *testing.T) {
	c := New(mustURL(t, testBaseURL), testAPIKey, "ua", Options{})
	p, err := c.encodePayload(testBatch(), testMeta())
	if err != nil {
		t.Fatalf("encodePayload() error = %v", err)
	}
	if p.contentEncoding != "gzip" {
		t.Fatalf("contentEncoding = %q, want gzip", p.contentEncoding)
	}
	if !json.Valid(gunzip(t, p.body)) {
		t.Fatal("decompressed body is not valid JSON")
	}
}

func TestEncodePayloadRejectsAboveAPIUncompressedCeiling(t *testing.T) {
	c := New(mustURL(t, testBaseURL), testAPIKey, "ua", Options{})
	// Large enough to exceed the 2,000,000-byte API ceiling while keeping the
	// local MaxPayloadChars budget higher so the API ceiling is the one tested.
	batch := largeBatch(70000)
	meta := testMeta()
	meta.MaxPayloadChars = MaxUncompressedPayloadBytes + 1000
	_, err := c.encodePayload(batch, meta)
	var tooLarge *domain.PayloadTooLargeError
	if !errors.As(err, &tooLarge) || !tooLarge.Local || tooLarge.MaxPayloadChars != MaxUncompressedPayloadBytes {
		t.Fatalf("error = %v, want local limit %d", err, MaxUncompressedPayloadBytes)
	}
}

func TestEncodePayloadDisableCompressionKeepsPlain(t *testing.T) {
	c := New(mustURL(t, testBaseURL), testAPIKey, "ua", Options{DisableCompression: true})
	p, err := c.encodePayload(largeBatch(200), testMeta())
	if err != nil {
		t.Fatalf("encodePayload() error = %v", err)
	}
	if p.contentEncoding != "" {
		t.Fatalf("contentEncoding = %q, want empty when compression disabled", p.contentEncoding)
	}
	if len(p.body) != p.rawChars || !json.Valid(p.body) {
		t.Fatal("expected the plain JSON body when compression is disabled")
	}
}

func TestEncodePayloadLocalLimitAppliesToUncompressedJSON(t *testing.T) {
	c := New(mustURL(t, testBaseURL), testAPIKey, "ua", Options{})
	batch := largeBatch(200)
	raw, err := json.Marshal(requestFrom(batch, testMeta()))
	if err != nil {
		t.Fatal(err)
	}

	meta := testMeta()
	meta.MaxPayloadChars = len(raw) - 1
	_, err = c.encodePayload(batch, meta)
	if !errors.Is(err, domain.ErrPayloadTooLarge) {
		t.Fatalf("error = %v, want ErrPayloadTooLarge", err)
	}
	var tooLarge *domain.PayloadTooLargeError
	if !errors.As(err, &tooLarge) || !tooLarge.Local || tooLarge.MaxPayloadChars != len(raw)-1 {
		t.Fatalf("PayloadTooLargeError = %+v, want Local with limit %d", tooLarge, len(raw)-1)
	}

	meta.MaxPayloadChars = len(raw)
	if _, err := c.encodePayload(batch, meta); err != nil {
		t.Fatalf("payload exactly at limit must be accepted, got %v", err)
	}
}

func TestEncodePayloadDefaultLimitWhenUnset(t *testing.T) {
	c := New(mustURL(t, testBaseURL), testAPIKey, "ua", Options{})
	batch := largeBatch(20000) // roughly 600 KB of JSON, above the 250000 default
	_, err := c.encodePayload(batch, testMeta())
	var tooLarge *domain.PayloadTooLargeError
	if !errors.As(err, &tooLarge) || tooLarge.MaxPayloadChars != defaultMaxPayloadChars {
		t.Fatalf("error = %v, want local limit %d", err, defaultMaxPayloadChars)
	}
}

// TestEncodePayloadHalfMegabyteBatchBelowNetworkBudget guards the ~500 KB
// batch target: the gzip body must stay under 120 KB (tech spec §11, item 4).
func TestEncodePayloadHalfMegabyteBatchBelowNetworkBudget(t *testing.T) {
	var sb strings.Builder
	for i := 0; sb.Len() < 480_000; i++ {
		fmt.Fprintf(&sb, "public class Service%d {\n    private final Repository repo%d;\n    public Result process(Request req) {\n        return repo%d.find(req.getId(), %d);\n    }\n}\n", i, i, i, i*7)
	}
	b := testBatch()
	b.Files[0].Content = []byte(sb.String())
	c := New(mustURL(t, testBaseURL), testAPIKey, "ua", Options{})
	meta := testMeta()
	meta.MaxPayloadChars = 500000
	p, err := c.encodePayload(b, meta)
	if err != nil {
		t.Fatalf("encodePayload() error = %v", err)
	}
	if p.contentEncoding != "gzip" {
		t.Fatalf("contentEncoding = %q, want gzip", p.contentEncoding)
	}
	if len(p.body) >= 120_000 {
		t.Fatalf("gzip body = %d bytes, want < 120000 (raw %d)", len(p.body), p.rawChars)
	}
}
