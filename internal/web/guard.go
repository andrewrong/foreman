package web

import (
	"net"
	"net/http"
	"slices"
	"strings"
)

// Headers the guards read. LoginHeader is set by tailscaled's serve proxy
// (the browser cannot forge it: web only accepts loopback sources, and
// tailscale serve overwrites it); ActionHeader is the custom header a POST
// must carry so a cross-site form or simple fetch cannot produce one.
const (
	LoginHeader  = "Tailscale-User-Login"
	ActionHeader = "X-Foreman-Web"
)

const csp = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; " +
	"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// guard wraps next with the checks of D-490 and the response headers. /healthz
// is the keeper's probe: it passes before any identity check and says nothing
// about the home.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" && r.Method == http.MethodGet {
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
	if login := r.Header.Get(LoginHeader); login == "" || !slices.Contains(s.o.AllowedLogins, login) {
		return "login not allowed"
	}
	if !strings.EqualFold(r.Host, s.o.Host) {
		return "unexpected host"
	}
	if r.Method != http.MethodPost {
		return ""
	}
	switch {
	case r.Header.Get("Origin") != "https://"+s.o.Host:
		return "origin mismatch"
	case r.Header.Get("Sec-Fetch-Site") != "same-origin":
		return "not same-origin"
	case !isJSON(r.Header.Get("Content-Type")):
		return "content type must be application/json"
	case r.Header.Get(ActionHeader) == "":
		return "missing " + ActionHeader
	}
	return ""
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
