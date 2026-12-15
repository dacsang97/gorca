package orcadserver

import (
	"compress/gzip"
	"net/http"
	"regexp"
	"strings"
)

var gzipQuality = regexp.MustCompile(`^(?:0(?:\.[0-9]{0,3})?|1(?:\.0{0,3})?)$`)

func acceptsWebClientGzip(values []string) bool {
	accepted := false
	for _, value := range values {
		for item := range strings.SplitSeq(value, ",") {
			coding, params, _ := strings.Cut(item, ";")
			switch strings.ToLower(strings.TrimSpace(coding)) {
			case "gzip", "x-gzip":
			default:
				continue
			}
			for param := range strings.SplitSeq(params, ";") {
				key, q, ok := strings.Cut(param, "=")
				if !ok || !strings.EqualFold(strings.TrimSpace(key), "q") {
					continue
				}
				q = strings.TrimSpace(q)
				if !gzipQuality.MatchString(q) || strings.Trim(q, "0.") == "" {
					return false
				}
			}
			accepted = true
		}
	}
	return accepted
}

func gzipWebClient(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Byte ranges must continue to address the original file representation.
		w.Header().Add("Vary", "Accept-Encoding")
		if r.Method != http.MethodGet || r.Header.Get("Range") != "" || !acceptsWebClientGzip(r.Header.Values("Accept-Encoding")) {
			next.ServeHTTP(w, r)
			return
		}
		wrapped := &webClientGzipWriter{ResponseWriter: w}
		next.ServeHTTP(wrapped, r)
		if wrapped.gzip != nil {
			_ = wrapped.gzip.Close()
		}
	})
}

type webClientGzipWriter struct {
	http.ResponseWriter
	gzip        *gzip.Writer
	wroteHeader bool
}

func (w *webClientGzipWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	h := w.Header()
	contentType, _, _ := strings.Cut(h.Get("Content-Type"), ";")
	if status == http.StatusOK && h.Get("Content-Length") != "0" && h.Get("Content-Encoding") == "" &&
		(strings.HasPrefix(contentType, "text/") || contentType == "application/javascript" || contentType == "application/json" || contentType == "image/svg+xml") {
		h.Del("Content-Length")
		h.Del("Accept-Ranges")
		h.Set("Content-Encoding", "gzip")
		w.gzip = gzip.NewWriter(w.ResponseWriter)
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *webClientGzipWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.gzip != nil {
		return w.gzip.Write(p)
	}
	return w.ResponseWriter.Write(p)
}
