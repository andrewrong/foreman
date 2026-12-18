package note

import (
	"errors"
	"strings"

	"github.com/andrewrong/foreman/internal/notify/ask"
)

// ErrHelp is returned by ParseArgs for -h/--help: print the usage, file nothing.
var ErrHelp = errors.New("help requested")

// ErrUsage is returned by ParseArgs for an unknown flag or a malformed command.
var ErrUsage = errors.New("bad note command")

// Args is what `foreman note [flags] <text>` asked for.
type Args struct {
	Text    string       // the note, or the question of --decide
	AskID   string       // --ask Q-id: attach an existing ask's buttons (D-516)
	Decide  bool         // --decide: the owner answers with a button (D-528)
	Options []ask.Option // --decide choices; 批准/不批准 when none were given
}

// ParseArgs reads the leading flags of a note. Anything flag-shaped that is not
// known is ErrUsage and -h/--help is ErrHelp, so `note --help` is never filed as
// a note; "--" ends the flags (D-528). A bad --option is the CheckOptions error.
func ParseArgs(args []string) (Args, error) {
	var a Args
	var raw []string
	for len(args) > 0 && len(args[0]) > 1 && args[0][0] == '-' {
		name, val, hasVal := strings.Cut(args[0], "=")
		args = args[1:]
		if name == "--" {
			break
		}
		if name == "-h" || name == "--help" {
			return a, ErrHelp
		}
		if name != "--ask" && name != "--decide" && name != "--option" {
			return a, ErrUsage
		}
		if !hasVal {
			if len(args) == 0 {
				return a, ErrUsage
			}
			val, args = args[0], args[1:]
		}
		switch val = strings.TrimSpace(val); {
		case val == "":
			return a, ErrUsage
		case name == "--ask":
			a.AskID = val
		case name == "--decide":
			a.Decide, a.Text = true, val
		default:
			raw = append(raw, val)
		}
	}
	if a.Decide {
		if len(args) > 0 || a.AskID != "" {
			return a, ErrUsage
		}
		return a.withOptions(raw)
	}
	if len(raw) > 0 {
		return a, ErrUsage
	}
	if a.Text = strings.TrimSpace(strings.Join(args, " ")); a.Text == "" {
		return a, ErrUsage
	}
	return a, nil
}

// withOptions reads the --option id=label values; none means 批准/不批准.
func (a Args) withOptions(raw []string) (Args, error) {
	a.Options = DefaultOptions()
	if len(raw) > 0 {
		a.Options = nil
		for _, r := range raw {
			id, label, _ := strings.Cut(r, "=")
			a.Options = append(a.Options, ask.Option{ID: strings.TrimSpace(id), Label: strings.TrimSpace(label)})
		}
	}
	return a, CheckOptions(a.Options)
}
