package server

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGzipped(t *testing.T) {
	body := strings.Repeat(`{"coin":"BTC","status":"executed"},`, 500)
	h := gzipped(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "999999") // must not survive compression
		io.WriteString(w, body)
	}))
	get := func(path, enc string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		if enc != "" {
			r.Header.Set("Accept-Encoding", enc)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	w := get("/api/proposals", "gzip, deflate, br")
	if w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Content-Length") != "" || w.Body.Len() >= len(body)/5 {
		t.Fatalf("compressed: encoding %q length %q, %d bytes for %d", w.Header().Get("Content-Encoding"), w.Header().Get("Content-Length"), w.Body.Len(), len(body))
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(zr); string(got) != body {
		t.Fatal("the body must round-trip")
	}
	if w := get("/api/proposals", ""); w.Header().Get("Content-Encoding") != "" || w.Body.String() != body {
		t.Fatal("a client without gzip gets plain bytes")
	}
	if w := get("/api/stream", "gzip"); w.Header().Get("Content-Encoding") != "" {
		t.Fatal("the event stream must not be compressed")
	}
}
