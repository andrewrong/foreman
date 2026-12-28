package validate

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// Caps on the real samples a draft carries (D-522): they travel in the spec and
// into the coder's workspace, so they stay small.
const (
	MaxInputSample = 32 << 10
	MaxInputsTotal = 128 << 10
)

// sampleProblems checks the optional inputs of a draft (D-522). An empty list is
// valid. Only two things reject: an input with neither a sample nor a reason
// there is none (E-SPEC.input.sample), and samples over the caps
// (E-SPEC.input.size). env.SampleCheck judges every sample (D-666).
func sampleProblems(inputs []model.Input, env LocalEnv) []string {
	var out []string
	total := 0
	for i, in := range inputs {
		name := in.Name
		if name == "" {
			name = fmt.Sprintf("#%d", i+1)
		}
		if strings.TrimSpace(in.Sample) == "" && strings.TrimSpace(in.SampleUnavailable) == "" {
			out = append(out, fmt.Sprintf("inputs[%s]: E-SPEC.input.sample: give a real sample, or sample_unavailable with the reason there is none", name))
		}
		if len(in.Sample) > MaxInputSample {
			out = append(out, fmt.Sprintf("inputs[%s]: E-SPEC.input.size: sample is %d bytes, over %d; cut it to a representative excerpt", name, len(in.Sample), MaxInputSample))
		}
		total += len(in.Sample)
		if env.SampleCheck != nil && strings.TrimSpace(in.Sample) != "" {
			out = append(out, env.SampleCheck(fmt.Sprintf("inputs[%d].sample", i), in)...)
		}
	}
	if total > MaxInputsTotal {
		out = append(out, fmt.Sprintf("inputs: E-SPEC.input.size: samples total %d bytes, over %d", total, MaxInputsTotal))
	}
	return out
}

// ExternalInputWithoutSamples is whether the title, goal or change items say
// the change parses or consumes an external tool, API or format while the
// draft carries no inputs (D-522). A text heuristic for a warning only: a miss
// costs nothing and a hit never rejects.
func ExternalInputWithoutSamples(d model.Draft) bool {
	if len(d.Inputs) > 0 {
		return false
	}
	text := strings.ToLower(d.Spec.Title + "\n" + d.Spec.Goal + "\n" + strings.Join(d.Spec.Change, "\n"))
	for _, p := range strings.Fields(externalPhrases) {
		if strings.Contains(text, strings.ReplaceAll(p, "_", " ")) {
			return true
		}
	}
	return false
}

// externalPhrases are the words that say a change consumes data from outside
// the repo, space separated with _ for inner spaces (a const, not a global).
const externalPhrases = "parse_the_output parse_the_stdout parse_stdout parses_the_output parsing_the_output " +
	"output_of_the stdout_of api_response response_format response_of_the scrape third-party third_party " +
	"external_api external_tool consume_the_output parse_the_response 解析 接口返回 命令输出 第三方 外部_api 外部api 外部工具 返回格式"

// SampleFormat is what a sample's content is, whatever its kind claims: "json",
// "jsonl" (lines of JSON objects or arrays) or "txt" (D-666).
func SampleFormat(sample string) string {
	if json.Valid([]byte(sample)) {
		return "json"
	}
	rows := 0
	for line := range strings.Lines(sample) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if (line[0] != '{' && line[0] != '[') || !json.Valid([]byte(line)) {
			return "txt"
		}
		rows++
	}
	if rows > 1 {
		return "jsonl"
	}
	return "txt"
}
