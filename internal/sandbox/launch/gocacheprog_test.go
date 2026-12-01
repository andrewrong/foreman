package launch

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type progCall struct {
	Cmd  string
	Aid  []byte
	Oid  []byte
	Body []byte
}

// serve runs the helper on the calls and returns the responses by ID.
func serve(t *testing.T, overlay, base string, calls []progCall) map[int64]progResponse {
	t.Helper()
	var in bytes.Buffer
	for i, c := range calls {
		req := map[string]any{"ID": i + 1, "Command": c.Cmd}
		if c.Aid != nil {
			req["ActionID"] = c.Aid
		}
		if c.Oid != nil {
			req["OutputID"] = c.Oid
		}
		if len(c.Body) > 0 {
			req["BodySize"] = len(c.Body)
		}
		raw, _ := json.Marshal(req)
		in.Write(raw)
		in.WriteByte('\n')
		if len(c.Body) > 0 {
			fmt.Fprintf(&in, "%q\n", base64.StdEncoding.EncodeToString(c.Body))
		}
	}
	in.WriteString(`{"ID":99,"Command":"close"}` + "\n")
	var out bytes.Buffer
	if err := RunGoCacheProg(&in, &out, overlay, base); err != nil {
		t.Fatal(err)
	}
	got := map[int64]progResponse{}
	dec := json.NewDecoder(&out)
	for dec.More() {
		var r progResponse
		if err := dec.Decode(&r); err != nil {
			t.Fatal(err)
		}
		got[r.ID] = r
	}
	if len(got[0].KnownCommands) != 3 {
		t.Fatalf("first response = %+v, want the known commands", got[0])
	}
	return got
}

func idOf(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }

func TestGoCacheProgPutThenGetServesOverlayAndBase(t *testing.T) {
	t.Parallel()
	overlay, base := t.TempDir(), t.TempDir()
	body := []byte("compiled output")
	if _, err := putEntry(base, idOf("a-base"), idOf2(body), body); err != nil {
		t.Fatal(err)
	}
	got := serve(t, overlay, base, []progCall{
		{Cmd: "put", Aid: idOf("a-new"), Oid: idOf2(body), Body: body},
		{Cmd: "get", Aid: idOf("a-base")},
		{Cmd: "get", Aid: idOf("a-none")},
	})
	if got[1].Err != "" || !strings.HasPrefix(got[1].DiskPath, overlay) {
		t.Errorf("put = %+v, want a file in the overlay", got[1])
	}
	if r := got[2]; r.Miss || r.Size != int64(len(body)) || !strings.HasPrefix(r.DiskPath, base) {
		t.Errorf("get of a base entry = %+v", r)
	}
	if !got[3].Miss {
		t.Errorf("get of an unknown action = %+v, want miss", got[3])
	}
	if n := len(files(t, base)); n != 2 {
		t.Errorf("base holds %d files, want the 2 it started with", n)
	}
	// What was put is served from the overlay by a later process.
	again := serve(t, overlay, base, []progCall{{Cmd: "get", Aid: idOf("a-new")}})
	if again[1].Miss || !strings.HasPrefix(again[1].DiskPath, overlay) {
		t.Errorf("get after put = %+v", again[1])
	}
}

func idOf2(b []byte) []byte { h := sha256.Sum256(b); return h[:] }

func TestGoCacheProgMalformedOrShortEntryIsMiss(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	body := []byte("0123456789")
	aid := idOf("a")
	if _, err := putEntry(base, aid, idOf2(body), body); err != nil {
		t.Fatal(err)
	}
	dp := entryPaths(base, idOf2(body), "-d")
	ap := entryPaths(base, aid, "-a")
	good, _ := os.ReadFile(ap)
	cases := map[string]func(){
		"truncated output": func() { os.WriteFile(dp, body[:3], 0o600) },
		"garbled entry":    func() { os.WriteFile(ap, []byte("v1 nonsense\n"), 0o600) },
		"wrong action id": func() {
			os.WriteFile(ap, bytes.Replace(good, []byte(fmt.Sprintf("%x", aid)), []byte(fmt.Sprintf("%x", idOf("b"))), 1), 0o600)
		},
		"no output file": func() { os.Remove(dp) },
		"huge entry":     func() { os.WriteFile(ap, bytes.Repeat([]byte("v1 "), 1000), 0o600) },
	}
	for name, damage := range cases {
		os.WriteFile(dp, body, 0o600)
		os.WriteFile(ap, good, 0o600)
		damage()
		if r := serve(t, t.TempDir(), base, []progCall{{Cmd: "get", Aid: aid}})[1]; !r.Miss {
			t.Errorf("%s: get = %+v, want a miss", name, r)
		}
	}
}

func TestGoCacheProgRejectsBodyThatIsNotItsOutputHash(t *testing.T) {
	t.Parallel()
	overlay := t.TempDir()
	got := serve(t, overlay, "", []progCall{{Cmd: "put", Aid: idOf("a"), Oid: idOf("other"), Body: []byte("x")}})
	if got[1].Err == "" || len(files(t, overlay)) != 0 {
		t.Errorf("put = %+v, files %v", got[1], files(t, overlay))
	}
}

func TestGoCacheProgConcurrentPutsOfOneEntryStayValid(t *testing.T) {
	t.Parallel()
	overlay := t.TempDir()
	body := bytes.Repeat([]byte("z"), 1<<16)
	var calls []progCall
	for i := 0; i < 16; i++ {
		calls = append(calls, progCall{Cmd: "put", Aid: idOf("same"), Oid: idOf2(body), Body: body})
	}
	got := serve(t, overlay, "", calls)
	for id, r := range got {
		if r.Err != "" {
			t.Errorf("response %d: %s", id, r.Err)
		}
	}
	if _, _, _, p, ok := lookupEntry(overlay, idOf("same")); !ok || filepath.Dir(p) == "" {
		t.Error("the entry is not valid after concurrent puts")
	}
	for f := range files(t, overlay) {
		if strings.Contains(f, ".tmp-") {
			t.Errorf("temp file left behind: %s", f)
		}
	}
}
