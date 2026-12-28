package validate

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// LocalEnv is what the project's local check (L0) provides. L0 is the text of
// its commands; a build tag, variable or endpoint that appears there is
// provided. The zero value provides nothing (D-296).
type LocalEnv struct {
	L0 string
	// Workflows reads the project's workflow files (repository path to text) so a
	// verify=ci name can be checked (D-435). nil, an error or no files: not checked.
	Workflows func() (map[string]string, error)
	// TextCheck is the privguard check of one draft field that reaches a commit
	// message or PR text (D-459): the problems for text, none when clean. nil: not checked.
	TextCheck func(field, text string) []string
	// PrivacyCheck judges every text of the draft for private data (D-649);
	// when set it replaces TextCheck. nil: not checked.
	PrivacyCheck func([]DraftText) []string
	// SampleCheck says why the sample of one input is not proven faked (D-666):
	// its problems, none when it is. nil: not checked.
	SampleCheck func(field string, in model.Input) []string
}

// DraftText is one string of a draft and the field that holds it.
type DraftText struct{ Field, Text string }

// L0Env is the environment the given L0 commands provide.
func L0Env(cmds [][]string) LocalEnv {
	lines := make([]string, len(cmds))
	for i, c := range cmds {
		lines[i] = strings.Join(c, " ")
	}
	return LocalEnv{L0: strings.Join(lines, "\n")}
}

var (
	goCmdRE   = regexp.MustCompile(`\bgo\s+(?:test|vet|build|run|install)\b`)
	tagsRE    = regexp.MustCompile(`(?:^|\s)--?tags(?:=|\s+)(?:"([^"]*)"|'([^']*)'|(\S+))`)
	envAssign = regexp.MustCompile(`(?:^|[\s;&|(])(?:export\s+|env\s+)?([A-Z][A-Z0-9_]*)=`)
	// extEnv names the variables that point at a service or carry its credentials.
	extEnv   = regexp.MustCompile(`^(PG[A-Z0-9_]*|DATABASE_URL|DB_[A-Z0-9_]+|[A-Z0-9_]*DSN|[A-Z0-9_]*_URL|REDIS[A-Z0-9_]*|MYSQL[A-Z0-9_]*|MONGO[A-Z0-9_]*|KAFKA[A-Z0-9_]*|[A-Z0-9_]*_(HOST|PORT|PASSWORD|TOKEN|SECRET|ADDR))$`)
	schemeRE = regexp.MustCompile(`\b(postgres(?:ql)?|redis|mysql|mongodb|amqp|kafka)://`)
	hostPort = regexp.MustCompile(`\b(localhost|127\.0\.0\.1|0\.0\.0\.0):\d{2,5}\b`)
)

// localEnvProblems rejects verify=command items whose command needs a build
// tag, an environment variable or a service endpoint the project's L0 does not
// provide: such a command can never pass in the sandbox, so it would burn
// repair rounds. The item belongs to CI (verify=ci).
func localEnvProblems(outcome []model.Acceptance, env LocalEnv) []string {
	var out []string
	for i, a := range outcome {
		if a.Verify != model.VerifyCommand {
			continue
		}
		for _, dep := range missingDeps(a.VerifyDetail, env.L0) {
			out = append(out, fmt.Sprintf("outcome[%d].verify_detail: E-ACC.local_env: %s: the command needs %s, which the project's local check (L0) does not provide, so it cannot pass locally; "+
				"re-express the item as verify=ci with verify_detail naming the CI job that runs it, e.g. `test-pg: TestX` (本地验收命令依赖 L0 没有的环境，请改为 CI 验证类型) (D-296)",
				i, a.ID, dep))
		}
	}
	return out
}

func missingDeps(cmd, l0 string) []string {
	var deps []string
	have := func(s string) bool { return strings.Contains(l0, s) }
	if goCmdRE.MatchString(cmd) {
		for _, m := range tagsRE.FindAllStringSubmatch(cmd, -1) {
			for _, tag := range strings.FieldsFunc(m[1]+m[2]+m[3], func(r rune) bool { return r == ',' || r == ' ' }) {
				if !have(tag) {
					deps = append(deps, "build tag "+tag)
				}
			}
		}
	}
	for _, m := range envAssign.FindAllStringSubmatch(cmd, -1) {
		if extEnv.MatchString(m[1]) && !have(m[1]+"=") {
			deps = append(deps, "environment variable "+m[1])
		}
	}
	for _, m := range schemeRE.FindAllString(cmd, -1) {
		if !have(m) {
			deps = append(deps, "service URL "+m)
		}
	}
	for _, m := range hostPort.FindAllString(cmd, -1) {
		if !have(m) {
			deps = append(deps, "endpoint "+m)
		}
	}
	return deps
}

// textProblems checks the draft fields foreman copies into git or PR text: the
// title (PR title), the goal (PR body, commit subject) and the single step's
// goal (commit subject) (D-459).
func textProblems(d model.Draft, env LocalEnv) []string {
	if env.TextCheck == nil || env.PrivacyCheck != nil { // the wider scan covers these fields
		return nil
	}
	out := append(env.TextCheck("spec.title", d.Spec.Title), env.TextCheck("spec.goal", d.Spec.Goal)...)
	if d.SingleStep != nil {
		out = append(out, env.TextCheck("single_step.goal", d.SingleStep.Goal)...)
	}
	return out
}

// remoteRefProblems rejects verify=command items that hand git an origin/*
// revision (D-489): the pipeline's session clones have no remote-tracking refs,
// so git exits 128 and the requirement would stick in L0 with no way to amend.
func remoteRefProblems(outcome []model.Acceptance) []string {
	var out []string
	for i, a := range outcome {
		if a.Verify != model.VerifyCommand {
			continue
		}
		for _, ref := range model.GitOriginRefs(a.VerifyDetail) {
			out = append(out, fmt.Sprintf("outcome[%d].verify_detail: E-ACC.remote_ref: %s: the command passes %q to git, but session clones have no origin/* refs (git exits 128: bad revision), so it can never pass; "+
				"use the local branch name instead, e.g. `main` (会话克隆里没有 origin/* 远程引用，请改用本地分支名，如 main) (D-489)", i, a.ID, ref))
		}
	}
	return out
}
