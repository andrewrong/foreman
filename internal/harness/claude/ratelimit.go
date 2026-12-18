package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/resource/meter"
)

// rateLimitTail is how much of the end of stdout.log LastRateLimit reads: a
// long session's stream is many megabytes, and the newest event is near the
// end.
const rateLimitTail = 4 << 20

// LastRateLimit returns the newest rate_limit_event of the session stream in
// runDir (stdout.log) and the time claude wrote it (written_at; zero when the
// line has none). ok is false when the stream holds none or does not exist.
// Undecodable lines are skipped (D-515).
func LastRateLimit(runDir string) (info meter.ClaudeRateLimitInfo, at time.Time, ok bool, err error) {
	f, err := os.Open(filepath.Join(runDir, "stdout.log"))
	if errors.Is(err, os.ErrNotExist) {
		return info, at, false, nil
	}
	if err != nil {
		return info, at, false, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return info, at, false, err
	}
	partial := false
	if fi.Size() > rateLimitTail {
		if _, err := f.Seek(fi.Size()-rateLimitTail, io.SeekStart); err != nil {
			return info, at, false, err
		}
		partial = true // the first line starts somewhere in the middle
	}
	br := bufio.NewReader(f)
	for {
		line, rerr := br.ReadBytes('\n')
		if partial {
			partial = false
		} else if bytes.Contains(line, []byte(`"rate_limit_event"`)) {
			var l struct {
				Type          string          `json:"type"`
				RateLimitInfo json.RawMessage `json:"rate_limit_info"`
				WrittenAt     string          `json:"written_at"`
			}
			if json.Unmarshal(bytes.TrimSpace(line), &l) == nil && l.Type == "rate_limit_event" {
				if i, perr := meter.ParseClaudeRateLimitInfo(l.RateLimitInfo); perr == nil {
					info, ok, at = i, true, time.Time{}
					if t, terr := time.Parse(time.RFC3339Nano, l.WrittenAt); terr == nil {
						at = t
					}
				}
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return info, at, ok, nil
			}
			return info, at, ok, rerr
		}
	}
}
