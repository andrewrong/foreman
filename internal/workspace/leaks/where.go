package leaks

import (
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/privguard"
)

// fielded is a checker that records what it replaced, once told whose text it
// is given.
type fielded interface {
	Field(req, field string) privguard.Checker
}

// Field is c for the text that is field of requirement req (D-740).
func Field(c privguard.Checker, req, field string) privguard.Checker {
	if f, ok := c.(fielded); ok {
		return f.Field(req, field)
	}
	return c
}

// Field passes the names on to Inner.
func (c Checker) Field(req, field string) privguard.Checker {
	c.Inner = Field(c.Inner, req, field)
	return c
}

// TextFindings says where gate's rules match text.
func TextFindings(gate privguard.PushGate, text string) ([]privguard.Finding, error) {
	sc, err := textScanner(gate, false)
	if err != nil {
		return nil, err
	}
	return sc.ScanText("text", text), nil
}

// Lines are "<line>:<kind>" of found, without what matched.
func Lines(found []privguard.Finding) []string {
	var out []string
	for _, f := range found {
		if s := fmt.Sprintf("%d:%s", f.Line, f.Kind); !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// Where is Lines for the owner.
func Where(found []privguard.Finding) string {
	var out []string
	for _, l := range Lines(found) {
		line, kind, _ := strings.Cut(l, ":")
		out = append(out, "第 "+line+" 行（"+kind+"）")
	}
	return strings.Join(out, "、")
}
