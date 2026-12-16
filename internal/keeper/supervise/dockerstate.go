package supervise

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// DockerFileName is the record of the container watch under <service dir>/run
// (D-472); `foreman status` reads it in another process than the keeper.
const DockerFileName = "docker-watch.json"

// What the watch saw of a docker service's containers.
const (
	DockerRunning   = "running"
	DockerStopped   = "stopped"
	DockerUnhealthy = "unhealthy"
	DockerUnknown   = "unknown" // docker did not answer
)

// DockerState is the last watch verdict, since when it holds, why, and how
// the owner notice stands: Bad counts consecutive stopped or unhealthy checks
// and Notified says the owner was told, so a keeper restart repeats nothing.
// AskID is the restart question of a stop foreman did not do (D-479), kept
// from the second bad check until the service runs again; AskDone says it was
// answered and acted on. Unreachable says the owner was told that docker does
// not answer, until it does.
type DockerState struct {
	State    string    `json:"state"`
	Since    time.Time `json:"since"`
	Detail   string    `json:"detail,omitempty"`
	Bad      int       `json:"bad,omitempty"`
	Notified bool      `json:"notified,omitempty"`

	AskID       string `json:"ask_id,omitempty"`
	AskDone     bool   `json:"ask_done,omitempty"`
	Unreachable bool   `json:"unreachable,omitempty"`
}

func dockerPath(dir string) string { return filepath.Join(dir, "run", DockerFileName) }

// ReadDocker returns the watch record of the service in dir; false before the
// first check.
func ReadDocker(dir string) (DockerState, bool) {
	raw, err := os.ReadFile(dockerPath(dir))
	var st DockerState
	if err != nil || json.Unmarshal(raw, &st) != nil || st.State == "" {
		return DockerState{}, false
	}
	return st, true
}

// WriteDocker replaces the watch record of the service in dir.
func WriteDocker(dir string, st DockerState) {
	_ = os.MkdirAll(filepath.Dir(dockerPath(dir)), 0o700)
	raw, _ := json.Marshal(st)
	tmp := dockerPath(dir) + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, dockerPath(dir))
	}
}

// DockerText is the `foreman status` text of the docker service in dir: what
// the watch saw last, unknown before its first check; an owner stop (D-478)
// shows at once, not at the next check.
func DockerText(dir string) string {
	st, ok := ReadDocker(dir)
	switch {
	case (Spec{Dir: dir}).OwnerStopped():
		return "已停止（owner 停止）"
	case !ok || st.State == DockerUnknown:
		return "状态未知（docker 未答复或尚未检查）"
	case st.State == DockerRunning:
		return "运行中"
	case st.State == DockerStopped && st.AskID != "" && !st.AskDone:
		return "已停止（非 foreman 停止，等待 owner 决定）"
	case st.State == DockerStopped:
		return "已停止：" + st.Detail
	}
	return "不健康：" + st.Detail
}
