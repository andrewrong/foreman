package check

import (
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// hygieneHints are the fixed fix hints per class (D-323 S2).
func hygieneHint(class string) string {
	switch class {
	case "H1":
		return "write only under TMPDIR (os.TempDir / t.TempDir): temp files, unix socket dirs, caches, lock files"
	case "H2":
		return "tests must not use the network: stub the service or use a local fixture"
	case "H3":
		return "do not bind a fixed port: listen on port 0 and read back the assigned port"
	}
	return ""
}

// hygieneClass returns the class of one failing test's output, or "". A real
// assertion failure is none of them.
func hygieneClass(text string) string {
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, "address already in use"):
		return "H3"
	case strings.Contains(low, "operation not permitted") || strings.Contains(low, "read-only file system") ||
		strings.Contains(low, "socket path too long"):
		return "H1"
	case envTestSignature(text) != "":
		return "H2"
	}
	return ""
}

// ClassifyHygiene classifies the failing tests of an L0 log (D-323 S2) by the
// D-320 signatures. ok is the verdict of that run.
func ClassifyHygiene(log string, ok bool) model.Hygiene {
	h := model.Hygiene{Known: true, OK: ok}
	if ok {
		return h
	}
	blocks := map[string]string{}
	var pending []string
	var cur string
	for _, line := range strings.Split(log, "\n") {
		line = strings.TrimRight(line, "\r")
		if m := goFailTest.FindStringSubmatch(line); m != nil {
			cur = m[1]
			pending = append(pending, cur)
			blocks[cur] += line + "\n"
			continue
		}
		if m := goFailPkg.FindStringSubmatch(line); m != nil {
			for _, tn := range pending {
				if c := hygieneClass(blocks[tn]); c != "" {
					h.Items = append(h.Items, model.HygieneItem{Class: c, Pkg: m[1], Test: tn, Hint: hygieneHint(c)})
				}
			}
			pending, cur, blocks = nil, "", map[string]string{}
			continue
		}
		if cur != "" {
			blocks[cur] += line + "\n"
		}
	}
	return h
}
