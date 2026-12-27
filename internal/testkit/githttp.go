package testkit

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// GitHTTP serves the bare repositories under a directory the way a git host
// does, over real TLS and `git http-backend`, without a network: a local proxy
// sends every host there, so a checkout keeps an https://github.com/ origin.
type GitHTTP struct {
	proxy, ca string
	mu        sync.Mutex
	seen      []string
}

// NewGitHTTP serves root. With a token, a request is answered only when it
// authenticates with it (a private repository); "" is a public one.
func NewGitHTTP(t testing.TB, root, token string) *GitHTTP {
	t.Helper()
	bin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	s := &GitHTTP{}
	backend := &cgi.Handler{Path: bin, Args: []string{"http-backend"},
		Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := r.Header.Get("Authorization"); h != "" {
			s.mu.Lock()
			s.seen = append(s.seen, h)
			s.mu.Unlock()
		}
		if _, pw, ok := r.BasicAuth(); token != "" && (!ok || pw != token) {
			w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "testkit"},
		DNSNames:  []string{"github.com", "git.example.test"},
		NotBefore: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), NotAfter: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	s.ca = filepath.Join(t.TempDir(), "ca.pem")
	WriteFile(t, s.ca, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})))

	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { tunnel(w, srv.Listener.Addr().String()) }))
	t.Cleanup(proxy.Close)
	s.proxy = proxy.URL
	return s
}

// tunnel answers a CONNECT by piping the connection to addr.
func tunnel(w http.ResponseWriter, addr string) {
	up, err := net.Dial("tcp", addr)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	down, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		up.Close()
		return
	}
	_, _ = io.WriteString(down, "HTTP/1.1 200 Connection established\r\n\r\n")
	go func() { _, _ = io.Copy(up, down); up.Close() }()
	_, _ = io.Copy(down, up)
	down.Close()
}

// Point makes the checkout in dir fetch origin through this server.
func (s *GitHTTP) Point(t testing.TB, dir, origin string) {
	t.Helper()
	for _, kv := range [][2]string{{"remote.origin.url", origin}, {"http.proxy", s.proxy}, {"http.sslCAInfo", s.ca}} {
		Git(t, dir, "config", kv[0], kv[1])
	}
}

// Credentials returns the Authorization headers received so far.
func (s *GitHTTP) Credentials() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.seen)
}
