package privreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/andrewrong/foreman/internal/harness/claude"
)

// askModel is the reviewing model, its id written in full.
const askModel = "claude-haiku-5-5"

// costEnv names the file the model command appends the cost of each call to;
// the daily job sets it on privguard, which passes its environment on.
const costEnv = "FOREMAN_PRIVACY_COSTS"

// CostFile is the cost file named in the environment, "" outside the daily job.
func CostFile() string { return os.Getenv(costEnv) }

// Model is one tool-less consult of a model.
type Model interface {
	Oneshot(context.Context, claude.OneshotSpec) (claude.OneshotResult, error)
}

type cost struct {
	CostUSD float64 `json:"cost_usd"`
}

// Ask is privguard's [review] command: the prompt on stdin goes to one call of
// the model, and stdout gets the bare JSON object of the answer or nothing.
// Only the cost of the call is recorded, never the prompt or the answer.
func Ask(ctx context.Context, m Model, stdin io.Reader, stdout io.Writer, costFile string) error {
	prompt, err := io.ReadAll(stdin)
	if err != nil {
		return err
	}
	res, err := m.Oneshot(ctx, claude.OneshotSpec{Model: askModel, Prompt: string(prompt), NoSession: true, Effort: "medium",
		System: "Answer with the JSON object the message asks for and nothing else."})
	if err != nil {
		return err
	}
	if costFile != "" {
		if err := appendCost(costFile, res.CostUSD); err != nil {
			return err
		}
	}
	answer, err := bareJSON(res.Text)
	if err != nil {
		return err
	}
	_, err = io.WriteString(stdout, answer)
	return err
}

func appendCost(path string, usd float64) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(json.NewEncoder(f).Encode(cost{usd}), f.Close())
}

// bareJSON strips a code fence around the reply. Anything else that is not the
// findings object is an error: a guess could turn a broken answer into "clean".
func bareJSON(reply string) (string, error) {
	s := strings.TrimSpace(reply)
	if rest, ok := strings.CutPrefix(s, "```"); ok {
		if body, ok := strings.CutSuffix(rest, "```"); ok {
			_, body, _ = strings.Cut(body, "\n") // the fence's language tag
			s = strings.TrimSpace(body)
		}
	}
	var v struct {
		Findings *[]struct {
			Block int    `json:"block"`
			Line  int    `json:"line"`
			Code  string `json:"code"`
		} `json:"findings"`
	}
	d := json.NewDecoder(strings.NewReader(s))
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil || v.Findings == nil || d.InputOffset() != int64(len(s)) {
		return "", fmt.Errorf("the reply is not the findings JSON object (%d bytes)", len(reply))
	}
	return s, nil
}
