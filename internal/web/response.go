package web

import (
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
)

// writeText sends a complete HTML or CSS body, compressed if the client
// accepts it.
func writeText(w http.ResponseWriter, r *http.Request, status int, contentType string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Add("Vary", "Accept-Encoding")
	if !acceptsGzip(r) {
		w.WriteHeader(status)
		w.Write(body)
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	w.WriteHeader(status)
	zw := gzip.NewWriter(w)
	zw.Write(body)
	zw.Close()
}

// acceptsGzip reports whether the Accept-Encoding header names gzip with a
// weight above zero.
func acceptsGzip(r *http.Request) bool {
	codings := strings.Join(r.Header.Values("Accept-Encoding"), ",")
	for _, coding := range strings.Split(codings, ",") {
		name, param, _ := strings.Cut(coding, ";")
		if !strings.EqualFold(strings.TrimSpace(name), "gzip") {
			continue
		}
		key, value, weighted := strings.Cut(param, "=")
		if !weighted || !strings.EqualFold(strings.TrimSpace(key), "q") {
			return true
		}
		weight, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		return err == nil && weight > 0
	}
	return false
}
