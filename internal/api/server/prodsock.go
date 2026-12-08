package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// ProdSocketName is the socket a session finds in its run directory (D-337).
const ProdSocketName = "prod.sock"

// ProdSockets serves one socket per running session (D-337). The socket lives
// in the session's run directory, which the sandbox already lets the session
// reach, and answers POST ProdPath only: the caller is the run that owns it,
// so there is no credential to hand out or leak.
type ProdSockets struct {
	hooks *ProdHooks
	mu    sync.Mutex
	open  map[string]*sessionSock
}

type sessionSock struct {
	cancel context.CancelFunc
	done   chan struct{}
	path   string
}

// NewProdSockets serves the given hooks on the sockets it opens.
func NewProdSockets(h *ProdHooks) *ProdSockets {
	return &ProdSockets{hooks: h, open: map[string]*sessionSock{}}
}

// Use sets the hooks the sockets serve; the daemon calls it once its own
// configuration is loaded. Until then Open refuses.
func (p *ProdSockets) Use(h *ProdHooks) {
	p.mu.Lock()
	p.hooks = h
	p.mu.Unlock()
}

// Open binds dir/prod.sock (mode 0600) for runID and returns its path. A
// socket the run already has is replaced.
func (p *ProdSockets) Open(runID, dir string) (string, error) {
	if runID == "" {
		return "", errors.New("prod socket: empty run id")
	}
	path := filepath.Join(dir, ProdSocketName)
	if len(path) > maxSocketPath {
		return "", fmt.Errorf("prod socket path is %d bytes, over the %d limit", len(path), maxSocketPath)
	}
	p.mu.Lock()
	hooks := p.hooks
	p.mu.Unlock()
	if hooks == nil || hooks.Do == nil {
		return "", errors.New("prod socket: no prod hooks")
	}
	p.Close(runID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return "", err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return "", err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+ProdPath, prodHandler(hooks, func(r *ProdRequest) {
		r.Run, r.As = runID, ""
	}))
	ctx, cancel := context.WithCancel(context.Background())
	s := &sessionSock{cancel: cancel, done: make(chan struct{}), path: path}
	go func() {
		defer close(s.done)
		srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		go func() { <-ctx.Done(); _ = srv.Close() }()
		_ = srv.Serve(ln)
	}()
	p.mu.Lock()
	p.open[runID] = s
	p.mu.Unlock()
	return path, nil
}

// Close stops the socket of runID and removes its file; a run without one is
// a no-op.
func (p *ProdSockets) Close(runID string) {
	p.mu.Lock()
	s := p.open[runID]
	delete(p.open, runID)
	p.mu.Unlock()
	if s == nil {
		return
	}
	s.cancel()
	<-s.done
	_ = os.Remove(s.path)
}
