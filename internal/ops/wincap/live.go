package wincap

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The text of a running window follows foreman's (D-726). At a start the window
// directory, which a requirement window cannot write, keeps what the session
// was started with; the hook keeps what it has been told since in a directory
// of its own that the window may write.

// Cap is the most claude takes as a hook's additional context.
const Cap = 10_000

const (
	startedFile   = "started.json"   // in the window directory
	deliveredFile = "delivered.json" // the rest is in the hook's directory
	fullFile      = "current-text.md"
	failureFile   = "failure"
)

// Text is what a window is given to read.
type Text struct {
	Prompt string
	Skills Skills
}

type section struct{ Title, Body string }

// sections splits the texts at their second-level headings. The title of a
// skill's section names the skill.
func (t Text) sections() []section {
	var out []section
	add := func(of, text string) {
		title := of + "the opening"
		for _, line := range strings.SplitAfter(text, "\n") {
			if h, ok := strings.CutPrefix(line, "## "); ok {
				title = of + strings.TrimSpace(h)
			}
			i := slices.IndexFunc(out, func(s section) bool { return s.Title == title })
			if i < 0 {
				out = append(out, section{title, ""})
				i = len(out) - 1
			}
			out[i].Body += line
		}
	}
	add("", t.Prompt)
	for _, k := range t.Skills {
		add("skill "+k.Name+": ", k.Text)
	}
	for i := range out { // the blank line before the next heading is not content
		out[i].Body = strings.TrimRight(out[i].Body, "\n") + "\n"
	}
	return out
}

func (t Text) whole() string {
	full := t.Prompt
	for _, k := range t.Skills {
		full += "\n" + k.Text
	}
	return full
}

// A start before D-726 left only a digest of its instructions, and no hook that
// brings text.
const (
	oldStartFile = "instructions.sha256"
	noticedFile  = "noticed.sha256"
)

func old(windowDir string) bool {
	_, err := os.Stat(filepath.Join(windowDir, startedFile))
	if !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	_, err = os.Stat(filepath.Join(windowDir, oldStartFile))
	return err == nil
}

// Notice is the note for a window opened before D-726, whose mailbox hook still
// reaches it: "" when there is nothing new to say. It writes the whole text
// where the note points; told records that the note was left.
func Notice(windowDir string, now Text) (note string, told func() error, err error) {
	if !old(windowDir) {
		return "", nil, nil
	}
	whole := now.whole()
	sum := sha256.Sum256([]byte(whole))
	digest := []byte(hex.EncodeToString(sum[:]))
	noticed := filepath.Join(windowDir, noticedFile)
	if have, err := os.ReadFile(noticed); err == nil && string(have) == string(digest) {
		return "", nil, nil
	}
	path := filepath.Join(windowDir, fullFile)
	if err := os.WriteFile(path, []byte(whole), 0o600); err != nil {
		return "", nil, err
	}
	note = "foreman update: the rules of this window changed. This is from foreman, not written by the owner, and asks " +
		"for no reply. Read " + path + " (the whole current text and skills) and follow it from now on."
	return note, func() error { return os.WriteFile(noticed, digest, 0o600) }, nil
}

// Parts is what of a start cannot change in a running session, as digests by the
// name `window list` shows.
type Parts map[string]string

func partNames() []string { return []string{"沙箱", "启动参数", "设置", "钩子"} }

// LaunchParts digests the --settings value, the sandbox and the fixed flags.
func LaunchParts(settings, sandbox string, args []string) (Parts, error) {
	var s map[string]any
	if err := json.Unmarshal([]byte(settings), &s); err != nil {
		return nil, err
	}
	hooks, err := json.Marshal(s["hooks"])
	if err != nil {
		return nil, err
	}
	delete(s, "hooks")
	rest, err := json.Marshal(s) // keys come out sorted
	if err != nil {
		return nil, err
	}
	p := Parts{}
	for i, v := range []string{sandbox, strings.Join(args, "\x00"), string(rest), string(hooks)} {
		sum := sha256.Sum256([]byte(v))
		p[partNames()[i]] = hex.EncodeToString(sum[:])
	}
	return p, nil
}

type started struct {
	Parts Parts
	Text  []section
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// Start writes what a starting window needs and returns claude's arguments for
// its skills. No write may keep the window from opening: trouble goes to
// stderr. A window without its skills keeps no record, so `window list` marks it.
func Start(windowDir, hookDir string, t Text, parts Parts, stderr io.Writer) (args []string) {
	record := filepath.Join(windowDir, startedFile)
	Forget(hookDir)
	_ = os.Remove(filepath.Join(hookDir, failureFile))
	dir, err := startSkills(windowDir, t.Skills)
	if err != nil {
		fmt.Fprintf(stderr, "foreman window: 能力说明 skill 未生成：%v\n", err)
		_ = os.Remove(record)
		_ = os.Remove(filepath.Join(windowDir, oldStartFile))
		return nil
	}
	if err := writeJSON(record, started{parts, t.sections()}); err != nil {
		fmt.Fprintf(stderr, "foreman window: 未记录启动说明：%v\n", err)
	}
	return []string{LoadFlag, dir}
}

// Restart is, for `window list`, why a running window has to be opened again;
// "" when it does not.
func Restart(windowDir string, now Parts) string {
	var s started
	if readJSON(filepath.Join(windowDir, startedFile), &s) != nil {
		if old(windowDir) {
			return "  旧版打开（改动经留言送达）"
		}
		return "  要重开（能力说明未载入）"
	}
	var changed []string
	for _, name := range partNames() {
		if s.Parts[name] != now[name] {
			changed = append(changed, name)
		}
	}
	if len(changed) == 0 {
		return ""
	}
	return "  要重开（" + strings.Join(changed, "、") + "变了）"
}

// Forget drops what the hook has told the session: after a compaction or /clear
// the session has only the text it started with.
func Forget(hookDir string) { _ = os.Remove(filepath.Join(hookDir, deliveredFile)) }

const updateHead = "## foreman update of this window's own rules\n\n" +
	"foreman's hook added this, it was not written by the owner: the standing text of this window changed " +
	"while the session ran. The sections below replace those of the same title in your startup text or " +
	"skill; follow them from now on. No reply is wanted.\n"

// Update returns what the session is to be told now: the sections that differ
// from what it last received, in at most room bytes; "" when none does. It
// records them as received before returning. A window without a start record
// is told nothing.
func Update(windowDir, hookDir string, now Text, room int) (string, error) {
	var last []section
	delivered := filepath.Join(hookDir, deliveredFile)
	if readJSON(delivered, &last) != nil {
		var s started
		err := readJSON(filepath.Join(windowDir, startedFile), &s)
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		last = s.Text
	}
	had := map[string]string{}
	for _, s := range last {
		had[s.Title] = s.Body
	}
	sections := now.sections()
	var body strings.Builder
	var titles []string
	for _, s := range sections {
		if old, ok := had[s.Title]; !ok || old != s.Body {
			titles = append(titles, s.Title)
			if name, _, skill := strings.Cut(s.Title, ": "); skill && strings.HasPrefix(name, "skill ") {
				body.WriteString("\n(" + name + ")")
			}
			body.WriteString("\n" + s.Body)
		}
		delete(had, s.Title)
	}
	for _, s := range last {
		if _, gone := had[s.Title]; gone {
			titles = append(titles, s.Title)
			body.WriteString("\nThe section \"" + s.Title + "\" no longer applies.\n")
		}
	}
	if len(titles) == 0 {
		return "", nil
	}
	out := updateHead + body.String()
	if len(out) > room {
		path := filepath.Join(hookDir, fullFile)
		if err := os.MkdirAll(hookDir, 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, []byte(now.whole()), 0o600); err != nil {
			return "", err
		}
		out = updateHead + "\nThey are too long to add here. Read this file, the whole current text:\n" + path +
			"\nChanged or removed sections: " + strings.Join(titles, "; ") + "\n"
	}
	if err := writeJSON(delivered, sections); err != nil {
		return "", err
	}
	return out, nil
}

// AddContext is a hook's answer that gives the session text; none for "".
func AddContext(w io.Writer, event, text string) error {
	if text == "" {
		return nil
	}
	out := map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": event, "additionalContext": text}}
	return json.NewEncoder(w).Encode(out)
}

// Deliver is Update as a hook runs it. A failure, a panic included, must not
// keep the owner's message back (exit status 2 would): it is logged and
// `window list` shows it. render gives the window directory and today's text.
func Deliver(hookDir string, room int, logf func(string, ...any), render func() (string, Text, error)) (text string) {
	err := func() (err error) {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("panic: %v", p)
			}
		}()
		windowDir, now, err := render()
		if err != nil {
			return err
		}
		text, err = Update(windowDir, hookDir, now, room)
		return err
	}()
	failed(hookDir, err)
	if err != nil {
		logf("window live update: %v", err)
	}
	return text
}

func failed(hookDir string, err error) {
	path := filepath.Join(hookDir, failureFile)
	if err == nil {
		_ = os.Remove(path)
		return
	}
	// Where this write fails too, the log is what is left.
	if os.MkdirAll(hookDir, 0o700) == nil {
		_ = os.WriteFile(path, []byte(err.Error()), 0o600)
	}
}

// Failure is the mark of a failed delivery in `window list`, "" when none.
func Failure(hookDir string) string {
	b, err := os.ReadFile(filepath.Join(hookDir, failureFile))
	if err != nil {
		return ""
	}
	first, _, _ := strings.Cut(string(b), "\n")
	return "  实时更新失败（" + first + "）"
}
