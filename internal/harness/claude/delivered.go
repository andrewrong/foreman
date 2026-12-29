package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/harness/api"
)

// Delivered reports whether the session in runDir has handed over its result:
// result.json passes the check the Stop hook runs, and the last turn of
// stdout.log has ended (D-689). The CLI may stay up after that, waiting for
// commands the model left in the background.
func Delivered(runDir string, ctx api.ResultContext) bool {
	if problems, _ := api.CheckResultFile(filepath.Join(runDir, "result.json"), ctx); len(problems) > 0 {
		return false
	}
	return turnEnded(filepath.Join(runDir, "stdout.log"))
}

// turnEnded reports whether the latest line of a turn in the stream is its
// result: a system init, an assistant or a user line after it opens a new one.
// Other lines (rate limits, background task progress) say nothing about turns.
func turnEnded(path string) (ended bool) {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	br := bufio.NewReader(f)
	for {
		line, err := br.ReadBytes('\n')
		var l activityLine
		if json.Unmarshal(bytes.TrimSpace(line), &l) == nil {
			switch {
			case l.Type == "result":
				ended = true
			case l.Type == "assistant" || l.Type == "user" || (l.Type == "system" && l.Subtype == "init"):
				ended = false
			}
		}
		if err != nil {
			return ended
		}
	}
}
