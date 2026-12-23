package mockserver

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequestLogsSanitizeControlCharacters(t *testing.T) {
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(old) })

	handler := logRequests(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequest(http.MethodGet, "http://example.com/", nil)
	req.URL.Path = "/safe\x1b]52;c;payload\x07\x7fpath"
	handler.ServeHTTP(httptest.NewRecorder(), req)

	got := buf.String()
	for _, bad := range []string{"\x1b", "\x07", "\x7f"} {
		if strings.Contains(got, bad) {
			t.Fatalf("log output still contains control character %q: %q", bad, got)
		}
	}
	if !strings.Contains(got, "/safe]52;c;payloadpath") {
		t.Fatalf("log output lost visible path text: %q", got)
	}
}
