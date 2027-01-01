package web

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// ActionHeader is the custom header a POST must carry so a cross-site form or
// simple fetch cannot produce one.
const ActionHeader = "X-Foreman-Web"

const csp = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; " +
	"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// guard wraps next with the checks of D-490 and the response headers. /healthz
// is the keeper's probe: it passes before any identity check and says nothing
// about the home. /healthz/keeper is probed the same way (D-728) and says only
// whether keeper does its rounds, with times.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.URL.Path == "/healthz" || r.URL.Path == "/healthz/keeper") && r.Method == http.MethodGet {
			next.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if reason := s.deny(r); reason != "" {
			http.Error(w, reason, http.StatusForbidden)
			return
		}
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodPost:
			next.ServeHTTP(w, r)
		default: // OPTIONS (a CORS preflight) included: there is no CORS
			w.Header().Set("Allow", "GET, HEAD, POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})
}

// deny is why r is refused, "" when every guard passes.
func (s *Server) deny(r *http.Request) string {
	if !loopback(r.RemoteAddr) {
		return "source is not loopback"
	}
	if r.Method != http.MethodPost {
		return ""
	}
	switch {
	case !originMatchesHost(r.Header.Get("Origin"), r.Host):
		return "origin mismatch"
	case r.Header.Get("Sec-Fetch-Site") != "" && r.Header.Get("Sec-Fetch-Site") != "same-origin":
		return "not same-origin"
	case !isJSON(r.Header.Get("Content-Type")):
		return "content type must be application/json"
	case r.Header.Get(ActionHeader) == "":
		return "missing " + ActionHeader
	}
	return ""
}

// originMatchesHost is the config-free same-origin check: Origin must be
// present and its host (with port) must be the Host the request was sent to.
func originMatchesHost(origin, host string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || host == "" {
		return false
	}
	return strings.EqualFold(u.Host, host)
}

func loopback(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isJSON(ct string) bool {
	ct, _, _ = strings.Cut(ct, ";")
	return strings.EqualFold(strings.TrimSpace(ct), "application/json")
}
