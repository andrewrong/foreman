package integrate

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Packet is what the program reads from the repository for a reviewer (D-155):
// the reviewer is told it is complete, so it need not explore the repository
// to find the change, the code around it or where the changed symbols are used.
type Packet struct {
	Stat string // diff --stat of the change
	Diff string // the change with the widest context that fits MaxBytes
	Mode string // what Diff's context is: whole functions, or N lines
	Refs string // where the changed symbols are used outside the changed files
}

// Limits of a Packet. Diff is cut at MaxBytes; Refs keeps at most refSymbols
// symbols, refLines lines each and refBytes bytes in all.
const (
	statBytes  = 4 << 10
	refSymbols = 8
	refLines   = 10
	refBytes   = 6 << 10
	refLineLen = 200
)

// ReviewPacket reads the change base...head from the integration directory.
// The diff is taken with whole changed functions as context (-W) when that
// fits maxBytes, else with 10 lines, else with 3, and cut with a note as the
// last resort. A failing git call leaves the matching part empty: the
// reviewer then reads the repository itself, as before.
func (d *Dir) ReviewPacket(ctx context.Context, base, head string, maxBytes int) Packet {
	var p Packet
	rng := base + "..." + head
	if out, err := d.r.Run(ctx, d.Path, "diff", "--no-color", "--no-ext-diff", "--stat=100", rng); err == nil {
		p.Stat = clipTo(strings.TrimRight(out, "\n"), statBytes)
	}
	for _, m := range []struct{ mode, arg string }{{"whole changed functions", "-W"}, {"10 lines of context", "-U10"}, {"3 lines of context", "-U3"}} {
		out, err := d.r.Run(ctx, d.Path, "diff", "--no-color", "--no-ext-diff", m.arg, rng)
		if err != nil {
			break
		}
		p.Diff, p.Mode = out, m.mode
		if len(out) <= maxBytes {
			break
		}
	}
	if len(p.Diff) > maxBytes {
		p.Diff = p.Diff[:maxBytes] + "\n... (diff cut here; read the rest from the repository)\n"
	}
	p.Refs = d.symbolRefs(ctx, rng, head)
	return p
}

func clipTo(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n..."
}

// declRE matches a declaration line of a changed (+/-) line in a zero-context
// diff: Go func, method, type; Python def and class; TypeScript function,
// class, interface, type and exported const.
var declRE = regexp.MustCompile(`^[+-]\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?` +
	`(?:func\s+(?:\([^)]*\)\s*)?|type\s+|def\s+|class\s+|function\s+\*?|interface\s+|const\s+)([A-Za-z_][A-Za-z0-9_]{2,})`)

// changedSymbols returns, sorted and capped, the symbols a zero-context diff
// declares, removes, or sits inside of (the hunk header names the function).
func changedSymbols(zero string) []string {
	seen := map[string]bool{}
	var syms []string
	for _, line := range strings.Split(zero, "\n") {
		if strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "---") {
			continue
		}
		if strings.HasPrefix(line, "@@") {
			if _, fn, ok := strings.Cut(strings.TrimPrefix(line, "@@"), "@@"); ok {
				line = "+" + strings.TrimSpace(fn)
			}
		}
		if m := declRE.FindStringSubmatch(line); m != nil && !seen[m[1]] {
			seen[m[1]] = true
			syms = append(syms, m[1])
		}
	}
	sort.Strings(syms)
	if len(syms) > refSymbols {
		syms = syms[:refSymbols]
	}
	return syms
}

// symbolRefs lists, for the symbols declared or removed by the change, the
// lines outside the changed files that mention them. It is a plain word match
// (git grep -w) at head, so it can over-report; the reviewer judges.
func (d *Dir) symbolRefs(ctx context.Context, rng, head string) string {
	zero, err := d.r.Run(ctx, d.Path, "diff", "--no-color", "--no-ext-diff", "-U0", rng)
	if err != nil {
		return ""
	}
	files, err := d.r.Run(ctx, d.Path, "diff", "--name-only", rng)
	if err != nil {
		return ""
	}
	spec := []string{"--"}
	for i, f := range strings.Fields(files) {
		if i == 200 {
			break
		}
		spec = append(spec, ":(exclude,literal)"+f)
	}
	if len(spec) == 1 {
		spec = append(spec, ".")
	}
	var b strings.Builder
	for _, sym := range changedSymbols(zero) {
		args := append([]string{"grep", "-n", "-w", "-I", "--no-color", "-e", sym, head}, spec...)
		out, err := d.r.Run(ctx, d.Path, args...)
		if err != nil || strings.TrimSpace(out) == "" {
			continue
		}
		b.WriteString(refBlock(sym, head, out))
		if b.Len() > refBytes {
			b.WriteString("(more symbols cut)\n")
			break
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func refBlock(sym, head, out string) string {
	var b strings.Builder
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	fmt.Fprintf(&b, "%s (%d lines):\n", sym, len(lines))
	for i, l := range lines {
		if i == refLines {
			fmt.Fprintf(&b, "  ... %d more\n", len(lines)-refLines)
			break
		}
		l = strings.TrimPrefix(l, head+":")
		if len(l) > refLineLen {
			l = l[:refLineLen] + "..."
		}
		fmt.Fprintf(&b, "  %s\n", l)
	}
	return b.String()
}
