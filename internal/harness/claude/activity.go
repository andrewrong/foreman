package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// activityLine is the part of a stream-json line the silence check needs.
// Content stays raw: a user line may carry a plain string instead of blocks.
type activityLine struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type activityBlock struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	ToolUseID string `json:"tool_use_id"`
	Name      string `json:"name"`
	Text      string `json:"text"`
	Input     struct {
		Command string `json:"command"`
		Timeout *int64 `json:"timeout"` // Bash: milliseconds
	} `json:"input"`
}

// maxSummary bounds the one-line summary of the last event.
const maxSummary = 100

// ActivityOf reads runDir/stdout.log and reports what the stream shows about
// the session's progress: the latest event timestamp, a summary of the last
// event and the timeout of the Bash calls still running. A missing file is an
// empty Activity. Undecodable lines are skipped.
func ActivityOf(runDir string) (model.Activity, error) {
	f, err := os.Open(filepath.Join(runDir, "stdout.log"))
	if errors.Is(err, os.ErrNotExist) {
		return model.Activity{}, nil
	}
	if err != nil {
		return model.Activity{}, err
	}
	defer f.Close()
	return ReadActivity(f)
}

// ReadActivity is ActivityOf over a stream.
func ReadActivity(r io.Reader) (model.Activity, error) {
	var act model.Activity
	pending := map[string]time.Duration{} // Bash tool_use id -> its timeout (0: none set)
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 {
			noteActivity(&act, pending, line)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return act, err
		}
	}
	for _, d := range pending {
		act.PendingBashTimeout = max(act.PendingBashTimeout, d)
	}
	return act, nil
}

func noteActivity(act *model.Activity, pending map[string]time.Duration, line []byte) {
	var l activityLine
	if json.Unmarshal(line, &l) != nil || l.Type == "" {
		return
	}
	if ts, err := time.Parse(time.RFC3339Nano, l.Timestamp); err == nil && ts.After(act.LastEventAt) {
		act.LastEventAt = ts
	}
	act.Last = l.Type
	if l.Subtype != "" {
		act.Last += "/" + l.Subtype
	}
	var blocks []activityBlock
	if bytes.HasPrefix(bytes.TrimSpace(l.Message.Content), []byte("[")) {
		_ = json.Unmarshal(l.Message.Content, &blocks)
	}
	for _, b := range blocks {
		switch b.Type {
		case "tool_use":
			act.Last = "assistant tool_use " + b.Name
			if cmd := oneLine(b.Input.Command); cmd != "" {
				act.Last += ": " + cmd
			}
			if b.Name == "Bash" && b.ID != "" {
				pending[b.ID] = bashTimeout(b)
			}
		case "text":
			act.Last = "assistant text: " + oneLine(b.Text)
		case "tool_result":
			act.Last = "user tool_result"
			delete(pending, b.ToolUseID)
		}
	}
}

func bashTimeout(b activityBlock) time.Duration {
	if b.Input.Timeout == nil || *b.Input.Timeout <= 0 {
		return 0
	}
	return time.Duration(*b.Input.Timeout) * time.Millisecond
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxSummary {
		s = string(r[:maxSummary]) + "..."
	}
	return s
}

// RetryableEnd reports whether the session in runDir ended on a retryable API
// error: the final result event of stdout.log is an error that
// api.RetryableAPIError recognises. reason is the error's first line.
func RetryableEnd(runDir string) (reason string, ok bool) {
	sum := resultOf(runDir)
	if sum.Result == nil { // the CLI died before its result line: its stderr may name the API error (D-200)
		tail, _, kind := model.SessionTail(runDir)
		first, _, _ := strings.Cut(tail, "\n")
		return first, kind == model.FailOverloaded
	}
	return api.RetryableAPIError(*sum.Result)
}

// QuotaEnd reports whether the session in runDir ended on the usage limit of
// the model subscription (api.UsageLimit): the final result event of stdout.log
// is that error. resetAt is when the limit resets, zero when the message does
// not say; now resolves a clock time to its next occurrence.
func QuotaEnd(runDir string, now time.Time) (resetAt time.Time, ok bool) {
	sum := resultOf(runDir)
	if sum.Result == nil { // no result line: the CLI's stderr may carry the 429 or the limit text (D-200)
		tail, _, kind := model.SessionTail(runDir)
		if at, ok := api.UsageLimit(api.ResultEvent{IsError: true, Text: tail}, now); ok {
			return at, true
		}
		return time.Time{}, kind == model.FailQuota
	}
	if at, ok := api.UsageLimit(*sum.Result, now); ok {
		return at, true
	}
	// A 429 or rate_limit_error result is the same wait without a reset time (D-200).
	return time.Time{}, sum.Result.IsError && model.ClassifyFailure(sum.Result.Text) == model.FailQuota
}

// resultOf is the summary of the session's stream; empty when stdout.log is
// missing (a session that died before it wrote anything).
func resultOf(runDir string) api.Summary {
	f, err := os.Open(filepath.Join(runDir, "stdout.log"))
	if err != nil {
		return api.Summary{}
	}
	defer f.Close()
	return api.Collect(ParseStream(f), nil)
}
