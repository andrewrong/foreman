package launch

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// GOCACHEPROG helper (D-178). A Run reads the warm GOCACHE in place and writes
// only its own private overlay: get looks in the overlay, then in the
// read-only base; put writes the overlay. Entries use the layout of the Go
// disk cache, so the base is the unchanged warm gocache directory.

type progRequest struct {
	ID       int64
	Command  string
	ActionID []byte `json:",omitempty"`
	OutputID []byte `json:",omitempty"`
	BodySize int64  `json:",omitempty"`
}

type progResponse struct {
	ID            int64
	Err           string     `json:",omitempty"`
	KnownCommands []string   `json:",omitempty"`
	Miss          bool       `json:",omitempty"`
	OutputID      []byte     `json:",omitempty"`
	Size          int64      `json:",omitempty"`
	Time          *time.Time `json:",omitempty"`
	DiskPath      string     `json:",omitempty"`
}

// RunGoCacheProg serves the protocol on in/out until in closes or "close".
func RunGoCacheProg(in io.Reader, out io.Writer, overlay, base string) error {
	dec := json.NewDecoder(in)
	enc := json.NewEncoder(out)
	var mu sync.Mutex
	send := func(r progResponse) {
		mu.Lock()
		defer mu.Unlock()
		_ = enc.Encode(r)
	}
	send(progResponse{ID: 0, KnownCommands: []string{"get", "put", "close"}})
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		var req progRequest
		if err := dec.Decode(&req); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		var body []byte
		if req.Command == "put" && req.BodySize > 0 {
			if err := dec.Decode(&body); err != nil {
				return fmt.Errorf("put body: %w", err)
			}
		}
		if req.Command == "close" {
			wg.Wait()
			send(progResponse{ID: req.ID})
			return nil
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			send(handleProg(req, body, overlay, base))
		}()
	}
}

func handleProg(req progRequest, body []byte, overlay, base string) progResponse {
	r := progResponse{ID: req.ID}
	switch req.Command {
	case "get":
		for _, dir := range []string{overlay, base} {
			if dir == "" {
				continue
			}
			if oid, size, ts, path, ok := lookupEntry(dir, req.ActionID); ok {
				r.OutputID, r.Size, r.Time, r.DiskPath = oid, size, &ts, path
				return r
			}
		}
		r.Miss = true
	case "put":
		path, err := putEntry(overlay, req.ActionID, req.OutputID, body)
		if err != nil {
			r.Err = err.Error()
			return r
		}
		r.DiskPath = path
	default:
		r.Err = "unknown command " + req.Command
	}
	return r
}

func entryPaths(dir string, id []byte, suffix string) string {
	h := hex.EncodeToString(id)
	if len(h) < 4 {
		return ""
	}
	return filepath.Join(dir, h[:2], h+suffix)
}

// lookupEntry validates the action entry and its output file; anything
// malformed or inconsistent is a miss.
func lookupEntry(dir string, aid []byte) (oid []byte, size int64, ts time.Time, path string, ok bool) {
	ap := entryPaths(dir, aid, "-a")
	if ap == "" {
		return
	}
	raw, err := os.ReadFile(ap)
	if err != nil || len(raw) > 512 || !bytes.HasSuffix(raw, []byte("\n")) {
		return
	}
	f := strings.Fields(string(raw))
	if len(f) != 5 || f[0] != "v1" || f[1] != hex.EncodeToString(aid) || len(f[2]) != 64 {
		return
	}
	oid, err = hex.DecodeString(f[2])
	if err != nil {
		return nil, 0, ts, "", false
	}
	size, err = strconv.ParseInt(f[3], 10, 64)
	ns, err2 := strconv.ParseInt(f[4], 10, 64)
	if err != nil || err2 != nil || size < 0 {
		return nil, 0, ts, "", false
	}
	path = entryPaths(dir, oid, "-d")
	if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() || fi.Size() != size {
		return nil, 0, ts, "", false
	}
	return oid, size, time.Unix(0, ns), path, true
}

// putEntry writes the output file and the action entry into the overlay, each
// through a temp file and rename so concurrent go processes never see a
// partial entry.
func putEntry(overlay string, aid, oid, body []byte) (string, error) {
	if overlay == "" {
		return "", errors.New("no overlay")
	}
	sum := sha256.Sum256(body)
	if len(oid) != 32 || !bytes.Equal(sum[:], oid) {
		return "", errors.New("output id does not match the body")
	}
	dp := entryPaths(overlay, oid, "-d")
	ap := entryPaths(overlay, aid, "-a")
	if dp == "" || ap == "" {
		return "", errors.New("bad id")
	}
	if err := writeAtomic(dp, body); err != nil {
		return "", err
	}
	line := fmt.Sprintf("v1 %x %x %20d %20d\n", aid, oid, len(body), time.Now().UnixNano()) // real-clock: the Go command compares this stamp with its own wall clock
	if err := writeAtomic(ap, []byte(line)); err != nil {
		return "", err
	}
	return dp, nil
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		os.Remove(f.Name())
		return errors.Join(werr, cerr)
	}
	if err := os.Chmod(f.Name(), 0o600); err != nil {
		os.Remove(f.Name())
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		os.Remove(f.Name())
		return err
	}
	return nil
}

// maybeRunGoCacheProg serves the helper when the process was started as
// "<exe> -foreman-gocacheprog"; it never returns in that mode.
func maybeRunGoCacheProg() {
	if len(os.Args) < 2 || os.Args[1] != policy.FlagGoCacheProg {
		return
	}
	err := RunGoCacheProg(os.Stdin, os.Stdout, os.Getenv("GOCACHE"), os.Getenv(policy.EnvGoCacheBase))
	if err != nil {
		fmt.Fprintln(os.Stderr, "gocacheprog:", err)
		os.Exit(1)
	}
	os.Exit(0)
}
