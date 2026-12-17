package orcadserver

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestWebClientGzip(t *testing.T) {
	const source = "console.log('web shell');"
	// Use binary WOFF2 header bytes so FileServer won't sniff text on hosts
	// without a .woff2 MIME registration.
	const font = "wOF2\x00\x01\x00\x00"
	h := gzipWebClient(http.FileServer(http.FS(fstest.MapFS{
		"app.js":     {Data: []byte(source)},
		"font.woff2": {Data: []byte(font)},
	})))
	for _, tc := range []struct {
		name, method, path, encoding, byteRange, want string
		status                                        int
		compressed                                    bool
	}{
		{"gzip", "GET", "/app.js", "br, gzip;q=0.5", "", source, 200, true},
		{"legacy", "GET", "/app.js", "x-gzip", "", source, 200, true},
		{"disabled", "GET", "/app.js", "gzip;q=0", "", source, 200, false},
		{"malformed", "GET", "/app.js", "gzip;q=1.1", "", source, 200, false},
		{"identity", "GET", "/app.js", "", "", source, 200, false},
		{"range", "GET", "/app.js", "gzip", "bytes=0-6", "console", 206, false},
		{"head", "HEAD", "/app.js", "gzip", "", "", 200, false},
		{"font", "GET", "/font.woff2", "gzip", "", font, 200, false},
		{"missing", "GET", "/missing.js", "gzip", "", "404 page not found\n", 404, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, nil)
			r.Header.Set("Accept-Encoding", tc.encoding)
			if tc.byteRange != "" {
				r.Header.Set("Range", tc.byteRange)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			res := w.Result()
			defer res.Body.Close()
			if res.StatusCode != tc.status || (res.Header.Get("Content-Encoding") == "gzip") != tc.compressed || res.Header.Get("Vary") != "Accept-Encoding" {
				t.Fatalf("unexpected response: status=%d headers=%v", res.StatusCode, res.Header)
			}
			var body io.Reader = res.Body
			if tc.compressed {
				if res.Header.Get("Content-Length") != "" || res.Header.Get("Accept-Ranges") != "" {
					t.Fatalf("identity headers on compressed response: %v", res.Header)
				}
				gz, err := gzip.NewReader(body)
				if err != nil {
					t.Fatal(err)
				}
				defer gz.Close()
				body = gz
			}
			got, err := io.ReadAll(body)
			if err != nil || string(got) != tc.want {
				t.Fatalf("body = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
