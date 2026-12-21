package web

import (
	"mime"
	"net/http"
	"net/url"
	"strings"
)

// sameOrigin reports whether the request comes from one of the server's own
// pages. Referer only counts when the browser sent no Origin. The Host header
// is never consulted because the client controls it.
func (s *server) sameOrigin(r *http.Request) bool {
	source := r.Header.Get("Referer")
	if len(r.Header.Values("Origin")) > 0 {
		source = r.Header.Get("Origin")
	}
	return s.origins[originOf(source)]
}

// originOf returns the scheme://host[:port] of an HTTP URL in the form
// browsers send it, lowercase and without a default port, or "" if raw is not
// one.
func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Host)
	switch u.Scheme {
	case "http":
		host = strings.TrimSuffix(host, ":80")
	case "https":
		host = strings.TrimSuffix(host, ":443")
	default:
		return ""
	}
	return u.Scheme + "://" + host
}

func isForm(r *http.Request) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mediaType == "application/x-www-form-urlencoded"
}
