package check

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/reap"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// TestL0CheckGroupKilledAfterDaemonCrash (D-600): the process group of a running
// L0 command is recorded in the Run directory while it runs. When the daemon dies
// the record stays and the group lives on; the check that starts again for the
// same Run ends that group first, and the record is gone when it finishes.
// The "crash" is a first check that is simply never waited for: its group is
// alive when the second one starts, as it would be after a daemon kill.
func TestL0CheckGroupKilledAfterDaemonCrash(t *testing.T) {
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	req := w.req()
	rec := filepath.Join(req.RunDir, reap.L0GroupFile)
	ready, gate, finished := filepath.Join(w.root, "ready"), filepath.Join(w.root, "gate"), filepath.Join(w.root, "finished")
	for _, f := range []string{ready, gate} {
		if err := syscall.Mkfifo(f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	first := req
	// Waits for the record (so the test never races the recorder), then hangs on the gate.
	first.Commands = [][]string{{"sh", "-c", "until [ -s " + rec + " ]; do :; done; echo up > " + ready + "; read x < " + gate + "; echo done > " + finished}}
	done1 := make(chan model.Event, 1)
	go func() {
		ev, err := Run(context.Background(), w.env, first)
		if err != nil {
			t.Error(err)
		}
		done1 <- ev
	}()
	f, err := os.Open(ready)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bufio.NewReader(f).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	f.Close()
	raw, err := os.ReadFile(rec)
	if err != nil {
		t.Fatalf("no record of the running check's group: %v", err)
	}
	pid := recordedPid(t, raw)
	if pg, err := syscall.Getpgid(pid); err != nil || pg != pid {
		t.Fatalf("recorded pid %d is not a live group leader (pgid %d, %v)", pid, pg, err)
	}

	// The restart: the same Run's check starts again while the old group lives.
	second := req
	second.Commands = [][]string{{"true"}}
	if ev, err := Run(context.Background(), w.env, second); err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("restarted check: %+v, %v", ev, err)
	}
	// Were the old group still alive it finishes now; a killed one cannot write.
	g, err := os.OpenFile(gate, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = g.WriteString("go\n")
	g.Close()
	<-done1
	if _, err := os.Stat(finished); err == nil {
		t.Error("the old check's process group survived the restart of the check")
	}
	if _, err := os.Stat(rec); err == nil {
		t.Error("the group record is still there after both checks ended")
	}
}

func recordedPid(t *testing.T, raw []byte) int {
	t.Helper()
	var pf struct {
		Pid int `json:"pid"`
	}
	if err := json.Unmarshal(raw, &pf); err != nil || pf.Pid <= 0 {
		t.Fatalf("bad group record %q: %v (pid %s)", raw, err, strconv.Itoa(pf.Pid))
	}
	return pf.Pid
}
