// Package leaks runs the secret scanner of the projects' CI, gitleaks, over
// what a change adds (D-704). The privacy gate and the session hooks use it.
package leaks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/privguard"
)

// Version is the scanner the projects' CI runs (D-704).
const Version = "8.30.1"

// gitleaksFound is the exit code asked of gitleaks for findings, so that its
// own failures (exit 1) are never read as a result.
const gitleaksFound = 77

// Scanner runs gitleaks the way a project's CI does (D-704). The zero value is
// the pinned scanner; Argv replaces the program in tests.
type Scanner struct {
	Argv []string
	// Clean, when set, holds the ranges already scanned without a finding. The
	// pipeline asks again for one range many times (a wait for CI repeats it),
	// and the answer is fixed by the commits, the default branch and the scanner.
	Clean *sync.Map
}

func (l Scanner) argv(ctx context.Context) []string {
	if len(l.Argv) > 0 {
		return l.Argv
	}
	if bin, err := Binary(ctx); err == nil {
		return []string{bin}
	}
	return []string{"mise", "x", "gitleaks@" + Version, "--", "gitleaks"}
}

// Binary is the installed gitleaks of Version: the one on PATH, else mise's.
// It installs nothing.
func Binary(ctx context.Context) (string, error) {
	// A mise shim resolves to mise itself, which is not the program to run.
	if bin, err := exec.LookPath("gitleaks"); err == nil {
		if real, err := filepath.EvalSymlinks(bin); err == nil && filepath.Base(real) == "gitleaks" && runsVersion(ctx, real) {
			return real, nil
		}
	}
	out, err := exec.CommandContext(ctx, "mise", "where", "gitleaks@"+Version).Output()
	if err != nil {
		return "", fmt.Errorf("gitleaks %s is not on PATH and mise has no installed copy (mise where: %w)", Version, err)
	}
	bin := filepath.Join(strings.TrimSpace(string(out)), "gitleaks")
	if !runsVersion(ctx, bin) {
		return "", fmt.Errorf("%s does not run as gitleaks %s", bin, Version)
	}
	return bin, nil
}

func runsVersion(ctx context.Context, bin string) bool {
	out, err := exec.CommandContext(ctx, bin, "version").Output()
	return err == nil && strings.TrimSpace(string(out)) == Version
}

type leak struct {
	RuleID, File, Commit string
	StartLine, EndLine   int
}

type leakScan struct {
	ctx             context.Context
	argv, env       []string
	gitDir, scratch string
	stdin           string
	unread          *error          // see fileAt
	project         map[string]bool // the project's own rules that can match over several lines
	old             map[string]bool // the blocks over several lines that the default branch has
}

// Scan returns what gitleaks finds in what base..head adds: every commit of the
// range on its own, as CI scans it, the net change as the one commit that
// lasts, what only a merge commit holds, and the commit messages. trusted is the
// default branch: its config and ignore file are used, never the scanned
// commits' own, and lines it already has are not new. "" means base. Every way
// of not getting a result is an error.
func (l Scanner) Scan(ctx context.Context, dir, base, head, trusted string) ([]privguard.Finding, error) {
	scratch, err := os.MkdirTemp("", "fm-leaks")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	s := leakScan{ctx: ctx, scratch: scratch, unread: new(error), env: slices.DeleteFunc(privguard.ScrubbedGitEnv(), func(kv string) bool { return strings.HasPrefix(kv, "GITLEAKS_") })}
	tip := trusted
	if trusted == "" {
		trusted, tip = base, base
	} else if trusted, err = s.git(dir, "merge-base", head, tip); err != nil {
		// The default branch as of the change, not as it has moved since.
		return nil, err
	}
	ids, err := s.git(dir, "rev-parse", base+"^{commit}", head+"^{commit}", trusted+"^{commit}", tip+"^{commit}")
	if err != nil {
		return nil, err
	}
	id := strings.Fields(ids)
	base, head, trusted = id[0], id[1], id[2]
	exclude := "^" + base + " ^" + id[3]
	key := strings.Join(l.Argv, " ") + "\n" + ids
	if l.Clean != nil {
		if _, ok := l.Clean.Load(key); ok {
			return nil, nil
		}
	}
	if err := s.borrow(dir); err != nil {
		return nil, err
	}
	s.argv = l.argv(ctx)
	// Listed before the environment below, which changes how git reads files.
	commits, err := s.git(s.gitDir, strings.Fields("rev-list "+head+" "+exclude)...)
	if err != nil {
		return nil, err
	}
	s.env = append(s.env, "GIT_ATTR_SOURCE="+trusted, "GIT_AUTHOR_NAME=gate", "GIT_AUTHOR_EMAIL=gate@invalid",
		"GIT_COMMITTER_NAME=gate", "GIT_COMMITTER_EMAIL=gate@invalid")
	if err := s.config(trusted); err != nil {
		return nil, err
	}
	each, err := s.log(head + " " + exclude)
	if err != nil {
		return nil, err
	}
	net, err := s.git(s.gitDir, "commit-tree", head+"^{tree}", "-p", base, "-m", "gate")
	if err != nil {
		return nil, err
	}
	whole, err := s.log("-1 " + net)
	if err != nil {
		return nil, err
	}
	merged, err := s.merges(head + " " + exclude)
	if err != nil {
		return nil, err
	}
	said, err := s.messages(strings.Fields(commits))
	if err != nil {
		return nil, err
	}
	var heads []leak
	s.old, heads, err = s.oldAndNew(trusted, head, slices.ContainsFunc(slices.Concat(each, whole, merged), s.spans))
	if err != nil {
		return nil, err
	}
	var out []privguard.Finding
	seen := map[string]bool{}
	// By the text too: changed lines at the same place are new content, which
	// an approval of the old ones must not hide (D-709).
	keyOf := func(f leak, commit string) string {
		return fmt.Sprint(f.RuleID, f.File, f.StartLine, s.blockAt(commit, f))
	}
	add := func(f leak, commit string) {
		if seen[keyOf(f, commit)] || s.grandfathered(trusted, commit, f) {
			return
		}
		at := f.File + "@" + commit[:min(8, len(commit))]
		if f.EndLine > f.StartLine || s.project[f.RuleID] {
			at += "+" + strconv.Itoa(f.EndLine) // Line reads the whole finding back, and that it can span lines
		}
		out = append(out, privguard.Finding{Rule: "gitleaks", Kind: f.RuleID, File: at, Line: f.StartLine})
		seen[keyOf(f, commit)] = true
	}
	for _, f := range append(each, merged...) {
		add(f, f.Commit)
	}
	whole = slices.DeleteFunc(whole, func(f leak) bool { return s.known(trusted, head, f) })
	for _, f := range append(whole, heads...) {
		add(f, head)
	}
	assets, err := s.assets(strings.Fields(commits))
	if err != nil {
		return nil, err
	}
	if *s.unread != nil {
		return nil, *s.unread
	}
	out = append(append(out, said...), assets...)
	if len(out) == 0 && l.Clean != nil {
		l.Clean.Store(key, true)
	}
	return out, nil
}

// borrow makes s.gitDir: a repository with the objects of dir's and none of its
// settings, attributes or replacements, so that nothing set on this machine
// changes what git shows gitleaks (D-718).
func (s *leakScan) borrow(dir string) error {
	at, err := s.git(dir, "rev-parse", "--path-format=absolute", "--git-path", "objects", "--git-path", "shallow")
	if err != nil {
		return err
	}
	objects, shallow, _ := strings.Cut(at, "\n")
	files := map[string]string{
		"HEAD":                    "ref: refs/heads/none\n",
		"config":                  "[core]\n\trepositoryformatversion = 0\n\tbare = true\n\tattributesFile = /dev/null\n",
		"objects/info/alternates": objects + "\n",
		"refs/keep":               "",
	}
	if body, err := os.ReadFile(shallow); err == nil {
		files["shallow"] = string(body)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	s.gitDir = filepath.Join(s.scratch, "borrowed.git")
	for name, body := range files {
		path := filepath.Join(s.gitDir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			return err
		}
	}
	s.env = append(s.env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1")
	return nil
}

// blockAt is every line of the finding in the file at at, their exact bytes;
// "" if there are none.
func (s leakScan) blockAt(at string, f leak) string {
	return block(s.fileAt(at, f.File), f.StartLine, f.EndLine)
}

// fileAt is the file at rev, its exact bytes: a trimmed blank first line would
// shift every line number. "" when rev has no such file; any other failure is
// kept in s.unread and fails the scan, or two unread files would be the same.
func (s leakScan) fileAt(rev, file string) string {
	body, err := s.output(s.gitDir, "show", rev+":"+file)
	if err != nil {
		// A submodule's id is no file.
		if at, lsErr := s.output(s.gitDir, "ls-tree", rev, "--", file); lsErr != nil || at != "" && !strings.HasPrefix(at, "160000 ") {
			*s.unread = errors.Join(*s.unread, err, lsErr)
		}
	}
	return body
}

// block is lines start..end of body, "" when body has no such lines.
func block(body string, start, end int) string {
	lines := strings.Split(body, "\n")
	end = max(start, end)
	if start < 1 || end > len(lines) {
		return ""
	}
	return strings.Join(lines[start-1:end], "\n")
}

// grandfathered reports whether the finding carries a mark and is, as it stands,
// in the default branch's file: that mark keeps working (D-709), for a rule that
// can go on over several lines only with the whole block unchanged, in whichever
// file (D-721).
func (s leakScan) grandfathered(trusted, at string, f leak) bool {
	if !strings.Contains(s.blockAt(at, f), gitleaksMark) {
		return false
	}
	if s.spans(f) {
		return s.old[s.whole(at, f)]
	}
	return s.known(trusted, at, f)
}

// known reports whether all the lines found in the file at at are already in it
// at rev, together and in that order.
func (s leakScan) known(rev, at string, f leak) bool {
	return holds(s.fileAt(rev, f.File), s.blockAt(at, f))
}

// merges returns what only the merge commits selected by revs add. git shows a
// merge against each of its parents; a line one of them has was judged with
// that parent's history, or is the default branch's.
func (s leakScan) merges(revs string) ([]leak, error) {
	list, err := s.git(s.gitDir, strings.Fields("rev-list --merges --parents "+revs)...)
	if err != nil || list == "" {
		return nil, err
	}
	parents := map[string][]string{}
	for _, l := range strings.Split(list, "\n") {
		ids := strings.Fields(l)
		parents[ids[0]] = ids[1:]
	}
	found, err := s.log("-m --merges " + revs)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(found, func(f leak) bool {
		return slices.ContainsFunc(parents[f.Commit], func(p string) bool { return s.known(p, f.Commit, f) })
	}), nil
}

// messages scans what the commits say: gitleaks reads no message of a history,
// and a message's lines (the PR-Body trailers) end up on GitHub.
func (s leakScan) messages(commits []string) ([]privguard.Finding, error) {
	texts := map[string]string{}
	for _, id := range commits {
		raw, err := s.git(s.gitDir, "cat-file", "commit", id)
		if err != nil {
			return nil, err
		}
		_, texts[id[:8]], _ = strings.Cut(raw, "\n\n")
	}
	found, err := s.texts(texts)
	var out []privguard.Finding
	for _, f := range found {
		out = append(out, privguard.Finding{Rule: "gitleaks", Kind: f.RuleID, File: message + filepath.Base(f.File), Line: f.StartLine})
	}
	return out, err
}

// texts scans each text as a file of the name it is keyed by.
func (s leakScan) texts(texts map[string]string) ([]leak, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	dir := filepath.Join(s.scratch, "texts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	// gitleaks does not read a file whose first bytes are those of a binary
	// format, and a text may start with them. One blank line longer than the
	// furthest such mark (ISO 9660, at 32769) goes ahead of it.
	head := strings.Repeat(" ", 33<<10) + "\n"
	for name, text := range texts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(head+text+"\n"), 0o600); err != nil {
			return nil, err
		}
	}
	found, err := s.run([]string{"dir"}, dir)
	for i := range found {
		found[i].StartLine-- // the blank line
	}
	return found, err
}

// Text returns what gitleaks' default rules find in text bound for GitHub. A
// text scanned in full without a finding is not scanned again: the pipeline asks
// about one pull request body at every poll.
func (l Scanner) Text(ctx context.Context, text string) ([]leak, error) {
	key := fmt.Sprintf("text %s %x", Version, sha256.Sum256([]byte(text)))
	if l.Clean != nil {
		if _, ok := l.Clean.Load(key); ok {
			return nil, nil
		}
	}
	scratch, err := os.MkdirTemp("", "fm-leaks")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	// No allow mark counts in text that is being sent (D-711).
	argv := append(slices.Clone(l.argv(ctx)), "--ignore-gitleaks-allow")
	s := leakScan{ctx: ctx, scratch: scratch, argv: argv, env: slices.DeleteFunc(privguard.ScrubbedGitEnv(), func(kv string) bool { return strings.HasPrefix(kv, "GITLEAKS_") })}
	if err := os.WriteFile(filepath.Join(scratch, ".gitleaks.toml"), []byte("[extend]\nuseDefault = true\n"), 0o600); err != nil {
		return nil, err
	}
	found, err := s.texts(map[string]string{"text": text})
	if err == nil && len(found) == 0 && l.Clean != nil {
		l.Clean.Store(key, true)
	}
	return found, err
}

// config writes the config and ignore file of rev beside the scan.
func (s *leakScan) config(rev string) error {
	for name, fallback := range map[string]string{".gitleaks.toml": "[extend]\nuseDefault = true\n", ".gitleaksignore": ""} {
		body := fallback
		have, err := s.git(s.gitDir, "ls-tree", "--name-only", rev, "--", name)
		if err != nil {
			return err
		}
		if have != "" {
			if body, err = s.git(s.gitDir, "show", rev+":"+name); err != nil {
				return err
			}
		}
		if err := os.WriteFile(filepath.Join(s.scratch, name), []byte(body+"\n"), 0o600); err != nil {
			return err
		}
		if name == ".gitleaks.toml" {
			if s.project, err = projectSpans(body); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s leakScan) git(dir string, args ...string) (string, error) {
	out, err := s.output(dir, args...)
	return strings.TrimSpace(out), err
}

// output is git's stdout as it is.
func (s leakScan) output(dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(s.ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env, cmd.Stdin = s.env, strings.NewReader(s.stdin)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("gitleaks gate: git %s: %w", args[0], err)
	}
	return string(out), nil
}

// log scans the commits logOpts selects. The source is the git directory, so
// that no file of a working tree is read as scan config.
func (s leakScan) log(logOpts string) ([]leak, error) {
	return s.run([]string{"git", "--log-opts", logOpts}, s.gitDir)
}

// run is one gitleaks call: mode is the subcommand and its own flags.
func (s leakScan) run(mode []string, source string) ([]leak, error) {
	report := filepath.Join(s.scratch, "report.json")
	_ = os.Remove(report)
	args := append(slices.Clone(s.argv[1:]), mode...)
	// No mark is honoured here: which ones count is decided above (D-709).
	args = append(args, "--ignore-gitleaks-allow", "--no-banner", "--no-color", "--redact", "--log-level", "error",
		"--exit-code", fmt.Sprint(gitleaksFound), "--report-format", "json", "--report-path", report,
		"--config", filepath.Join(s.scratch, ".gitleaks.toml"),
		"--gitleaks-ignore-path", filepath.Join(s.scratch, ".gitleaksignore"), source)
	cmd := exec.CommandContext(s.ctx, s.argv[0], args...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = s.scratch, s.env, 5*time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != gitleaksFound) {
		return nil, unscanned("%v: %s", err, stderr.String())
	}
	// A git failure inside gitleaks is only logged; the exit code says clean.
	if strings.Contains(stderr.String(), " ERR ") {
		return nil, unscanned("partial scan: %s", stderr.String())
	}
	raw, rerr := os.ReadFile(report)
	var found []leak
	if rerr == nil {
		rerr = json.Unmarshal(raw, &found)
	}
	if rerr != nil || (err != nil) != (len(found) > 0) {
		return nil, unscanned("no usable report")
	}
	return found, nil
}

func unscanned(format string, a ...any) error {
	msg := fmt.Sprintf(format, a...)
	return fmt.Errorf("gitleaks %s gate could not run, nothing passed: %s", Version, privguard.Redact(msg[max(0, len(msg)-500):]))
}
