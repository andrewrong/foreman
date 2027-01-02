package suite

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"
)

// scriptFile reports a file a command runs as a script: "" is a Makefile or an
// executable without extension; a test file is what a script runs, not one.
func scriptFile(file string) bool {
	return slices.Contains([]string{"", ".sh", ".bash", ".mjs", ".cjs", ".js", ".ts", ".mts", ".cts", ".py", ".rb", ".pl"}, path.Ext(file)) &&
		!nodeTest.MatchString(file) && !pythonTest.MatchString(file)
}

// packageScripts are the scripts of dir's package.json when words run a package
// manager (nil otherwise); ok is false when they cannot be told, as when a flag
// sends the manager to another package.
func packageScripts(dir string, words []string, read Reader) (scripts map[string]string, ok bool) {
	if !slices.ContainsFunc(words, func(w string) bool { return slices.Contains([]string{"npm", "pnpm", "yarn", "bun"}, path.Base(w)) }) {
		return nil, true
	}
	elsewhere := []string{"-C", "--prefix", "--dir", "--filter", "-F", "-w", "--workspace", "--workspaces", "-r", "--recursive", "--cwd"}
	if read == nil || slices.ContainsFunc(words, func(w string) bool {
		flag, _, _ := strings.Cut(w, "=")
		return slices.Contains(elsewhere, flag)
	}) {
		return nil, false
	}
	var pkg struct{ Scripts map[string]string }
	text, ok := read(path.Join(dir, "package.json"))
	if !ok || json.Unmarshal([]byte(text), &pkg) != nil {
		return nil, false
	}
	if pkg.Scripts == nil {
		pkg.Scripts = map[string]string{}
	}
	return pkg.Scripts, true
}

// through is what a step goes through to the tests, as it is hashed.
type through struct {
	Scripts map[string]string `json:"scripts,omitempty"`
	Files   map[string]string `json:"files,omitempty"`
	queue   []part
	run     map[string]bool // the scripts already queued
}

// word takes one word of a command run in dir; scripts are the package's when
// the command runs a package manager, else nil.
func (t *through) word(dir, w string, scripts map[string]string, read Reader) {
	if _, value, ok := strings.Cut(w, "="); ok {
		w = value
	}
	if scripts != nil && (scripts[w] != "" || w == "test" || w == "t" || w == "run") {
		t.Scripts = scripts
	}
	if scripts[w] != "" && !t.run[w] {
		t.run[w] = true
		for _, name := range []string{"pre" + w, w, "post" + w} {
			t.queue = append(t.queue, parts(scripts[name])...)
		}
	}
	if w == "make" {
		w = "Makefile"
	}
	if file := path.Join(dir, w); read != nil && scriptFile(file) {
		if text, ok := read(file); ok {
			t.Files[file] = text
		}
	}
}

// reached is what the words a step runs in dir go through to the tests: the
// scripts of dir's package.json when a package manager runs one, and every
// script file named. indirect is false for a direct command; hash is "" when
// what is gone through cannot be read. Files those scripts import or call
// themselves are not read.
func reached(dir string, words []part, read Reader) (hash string, indirect bool) {
	t := through{Files: map[string]string{}, queue: words, run: map[string]bool{}}
	for len(t.queue) > 0 {
		next := t.queue[0].words
		t.queue = t.queue[1:]
		scripts, ok := packageScripts(dir, next, read)
		if !ok {
			return "", true
		}
		for _, w := range next {
			t.word(dir, w, scripts, read)
		}
	}
	if t.Scripts == nil && len(t.Files) == 0 {
		return "", false
	}
	raw, _ := json.Marshal(t) // map keys are sorted: the canonical form
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), true
}

// unpinned is why s, reached through a script, proves nothing: its [[ci]] rows
// do not record the content it goes through now; "" when they do or s is a
// direct command.
func (s ciStep) unpinned(read Reader) string {
	words := []part{{words: append(slices.Clone(s.cmd.prefix), s.cmd.args...)}}
	if s.row {
		words = parts(s.run)
	}
	hash, indirect := reached(s.dir, words, read)
	switch {
	case !indirect || slices.Contains(s.pin.hashes, hash) && hash != "":
		return ""
	case hash == "":
		return fmt.Sprintf("%s 的 job %s 步骤 #%d 经脚本到测试，但读不出脚本内容", s.file, s.job, s.at)
	}
	return fmt.Sprintf("%s 的 job %s 步骤 #%d 经脚本到测试，脚本内容和 [[ci]] 记的不一致或还没记；确认脚本仍跑全部测试后，在该步骤的 [[ci]] 行（没有就加，含 workflow、job、step、same_as）写上 script_hash = \"%s\"", s.file, s.job, s.at, hash)
}
