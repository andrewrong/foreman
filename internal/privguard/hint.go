package privguard

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// allowNote is the one exemption the P2 text rules have (privguard.yaml P2):
// an inline marker with a reason registered in .privguard/allow.yaml. It is
// never offered for P1 and P3, and there is no path or directory exemption.
const allowNote = " If the line really is a rule definition or a placeholder, an inline marker `privguard:allow <reason-id>` with a reason registered in .privguard/allow.yaml exempts that line; there is no path or directory exemption."

// kindHints (a function: no package globals) say, per finding kind, what the rule matches and how to resolve
// it. They are shown to the coder next to the finding lines (Refusal.Report)
// and never contain matched text. Keep them free of anything the rules match
// themselves: the report is redacted before it is stored.
func kindHints() map[string]string {
	return map[string]string{
		// P1
		"own-secret":      "a value foreman itself holds (a configured token or key). Remove it from the change; secrets are read from outside the repository at run time. No marker can exempt it.",
		"private-key":     "a private key header. Remove the key from the change; keys never belong in the repository. No marker can exempt it.",
		"url-credentials": "a URL with a user and password in it. Remove the credentials from the URL and read them from outside the repository. No marker can exempt it.",
		passwordKind:      "a password written into the file (a name with password, passwd or pwd assigned a quoted value). Read it from outside the repository (an environment or config reference such as ${DB_PASSWORD}). If it is a test value, mark that line `gitleaks:allow`, or `privguard:allow <reason-id>` with a registered reason.",
		// P2
		"abs-path":        "an absolute path that starts with a user-home, volume or private-temp prefix. Use a relative path, a placeholder directory name, or build the path at run time (t.TempDir, an environment variable)." + allowNote,
		"email":           "an email address that is not a noreply or reserved example address. Use a reserved example domain or a noreply address." + allowNote,
		"ipv4":            "an IPv4 address other than loopback, 0.0.0.0 or a documentation range. Use loopback, a placeholder name, or a configuration value." + allowNote,
		"host-port":       "a host name followed by a port. Use a placeholder name or build the address at run time in the test." + allowNote,
		"chat-id":         "a chat id shape (a minus sign, 100, then nine or more digits). Use a short fake id or inject the id at run time." + allowNote,
		"owner-literal":   "a value from the owner's private terms list (a user, host or account name). Replace it with a neutral placeholder." + allowNote,
		"project-pattern": "a project-declared private shape (business account or similar). Replace it with a neutral placeholder." + allowNote,
		// P3
		"forbidden-file":        "a file type that is never committed (env files, keys, databases, archives, screenshots). Remove the file from the change and keep it out of git.",
		"file-type-not-allowed": "a file type the project does not track yet. Use an existing text file type, or do not commit this file.",
		"too-large":             "a file over the size limit. Do not commit generated or bulky data; generate it in the test or shrink it.",
		"binary":                "binary content. Do not commit binaries; build them in the test or keep them out of the repository.",
		// P4
		"author-email":    "a commit author address that is not a noreply address. Commit with the configured noreply identity.",
		"committer-email": "a commit committer address that is not a noreply address. Commit with the configured noreply identity.",
	}
}

// Hint returns the explanation of a finding kind, or "" for an unknown kind.
// Kinds of P4 name findings ("name-email") share the hint of their text kind.
func Hint(kind string) string {
	hints := kindHints()
	if h, ok := hints[kind]; ok {
		return h
	}
	if rest, ok := strings.CutPrefix(kind, "name-"); ok {
		return hints[rest]
	}
	if kind == genericKind {
		return "a random-looking value after a key, secret, token or password name (advisory only: it does not refuse the push). If it is a credential, remove it and read it from outside the repository at run time."
	}
	if gl, err := loadGitleaks(); err == nil {
		for _, r := range gl.blocking {
			if r.id == kind {
				return "a known credential format (" + kind + "). Remove it; secrets are read from outside the repository at run time. No marker can exempt it."
			}
		}
	}
	return ""
}

// hintLines is one "kind [rule] matches ..." line per distinct kind of fs, in
// order of first appearance.
func hintLines(fs []Finding) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range fs {
		key := f.Kind + "/" + f.Rule
		if seen[key] {
			continue
		}
		seen[key] = true
		if h := Hint(f.Kind); h != "" {
			out = append(out, "- "+f.Kind+" ["+f.Rule+"] matches "+h)
		}
	}
	return out
}

var reportLine = regexp.MustCompile(`^(.+?)(?:@[0-9a-f]{4,40})?(?::(\d+))?: ([a-z0-9-]+) \[(P\d)\]$`)

// ParseReport reads back the finding lines of a Refusal.Report text; the
// commit part of a file name is dropped. Other lines are ignored.
func ParseReport(report string) []Finding {
	var out []Finding
	for _, l := range strings.Split(report, "\n") {
		if strings.HasPrefix(l, "- ") {
			continue // a hint line
		}
		m := reportLine.FindStringSubmatch(strings.TrimSpace(l))
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		out = append(out, Finding{File: m[1], Line: n, Kind: m[3], Rule: m[4]})
	}
	return out
}

// Repeat is a finding of a report that earlier reports of the same
// requirement already held: the same file, kind and rule.
type Repeat struct {
	Finding
	Times int // earlier reports that held it
}

// Repeats returns the findings of latest (a report text) that an earlier
// report already refused, by file, kind and rule (the line may move). No
// matched text is involved.
func Repeats(earlier []string, latest string) []Repeat {
	type key struct{ file, kind, rule string }
	count := map[key]int{}
	for _, rep := range earlier {
		once := map[key]bool{}
		for _, f := range ParseReport(rep) {
			once[key{f.File, f.Kind, f.Rule}] = true
		}
		for k := range once {
			count[k]++
		}
	}
	var out []Repeat
	seen := map[key]bool{}
	for _, f := range ParseReport(latest) {
		k := key{f.File, f.Kind, f.Rule}
		if seen[k] || count[k] == 0 {
			continue
		}
		seen[k] = true
		out = append(out, Repeat{Finding: f, Times: count[k]})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out
}

// Restate renders repeats for the coder's next prompt: what was refused again,
// how many times, and the explanation of the rule.
func Restate(reps []Repeat) []string {
	var out []string
	for _, r := range reps {
		where := r.File
		if r.Line > 0 {
			where += ":" + strconv.Itoa(r.Line)
		}
		line := "- " + where + ": " + r.Kind + " [" + r.Rule + "] was already refused " + strconv.Itoa(r.Times) +
			" earlier time(s) in this requirement and is refused again. Do not resubmit the same content."
		if h := Hint(r.Kind); h != "" {
			line += " The rule matches " + h
		}
		out = append(out, line)
	}
	return out
}
