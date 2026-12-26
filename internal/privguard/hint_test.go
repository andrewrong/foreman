package privguard

import (
	"strings"
	"testing"
)

// D-160 1: the refusal a coder sees says what each rule matches and how to fix
// it, and still holds no matched text.
func TestPrivguardRefusalExplainsRules(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	r.commit("fixture", noreplyAddr, map[string]string{"fixtures/note.txt": "mail " + email() + "\n"})
	ref := refusal(t, r.check(""))
	rep := ref.Report("step")
	if !strings.Contains(rep, "email [P2]") || !strings.Contains(rep, "an email address that is not a noreply") {
		t.Errorf("report does not explain email:\n%s", rep)
	}
	if !strings.Contains(rep, "Use a reserved example domain") || !strings.Contains(rep, "no path or directory exemption") {
		t.Errorf("report lacks the fix or the exemption rule:\n%s", rep)
	}
	if strings.Contains(rep, email()) {
		t.Errorf("report repeats matched text:\n%s", rep)
	}
	if redacted := Redact(rep); redacted != rep {
		t.Errorf("report changes under redaction, a hint matches a rule:\n%s\n%s", rep, redacted)
	}
}

// Every kind a rule can report has a hint; secrets and file rules never offer
// the inline marker (it cannot exempt them), except the password rule, which
// judges by shape and so honours it (D-635).
func TestPrivguardEveryKindHasAHint(t *testing.T) {
	kinds := map[string]string{}
	for _, r := range builtinRules() {
		kinds[r.kind] = r.rule
	}
	for _, k := range []string{"owner-literal", "project-pattern", "name-email"} {
		kinds[k] = RuleIdentity
	}
	for _, k := range []string{"forbidden-file", "file-type-not-allowed", "too-large", "binary"} {
		kinds[k] = RuleFiles
	}
	for _, k := range []string{"own-secret", "github-pat", "generic-secret"} {
		kinds[k] = RuleSecrets
	}
	for _, k := range []string{"author-email", "committer-email"} {
		kinds[k] = RuleCommit
	}
	for k, rule := range kinds {
		h := Hint(k)
		if h == "" {
			t.Errorf("kind %q has no hint", k)
			continue
		}
		if mentionsMarker := strings.Contains(h, "privguard:allow"); mentionsMarker != (rule == RuleIdentity || k == passwordKind) {
			t.Errorf("kind %q [%s]: hint mentions the marker = %v", k, rule, mentionsMarker)
		}
	}
}

func TestPrivguardRepeatsByFileAndKind(t *testing.T) {
	first := "step refused by privguard: x\nfixtures/a.json@1234abcd:3: email [P2]\nb.go@1234abcd:9: email [P2]"
	second := "step refused by privguard: x\nfixtures/a.json@99ffee00:7: email [P2]\nc.go@99ffee00:1: email [P2]\n- email [P2] matches text"
	reps := Repeats([]string{first}, second)
	if len(reps) != 1 || reps[0].File != "fixtures/a.json" || reps[0].Line != 7 || reps[0].Kind != "email" || reps[0].Times != 1 {
		t.Fatalf("repeats = %+v", reps)
	}
	if got := Restate(reps); len(got) != 1 || !strings.Contains(got[0], "fixtures/a.json:7") || !strings.Contains(got[0], "refused again") {
		t.Errorf("restate = %q", got)
	}
	if reps := Repeats([]string{first}, "step refused by privguard: x\nc.go@99ffee00:1: email [P2]"); len(reps) != 0 {
		t.Errorf("a new file is not a repeat: %+v", reps)
	}
}
