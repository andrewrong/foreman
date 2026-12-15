package tools

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// FileReply is the answer to an http request made with file output (D-448):
// the daemon sends it, the CLI writes Body to the file and prints a summary.
type FileReply struct {
	Status      int
	ContentType string
	Truncated   bool // the body was cut at the 16 MiB file cap
	Body        []byte
}

// FormatFileReply renders r as three header lines, a blank line and the body.
func FormatFileReply(r FileReply) string {
	ct := strings.NewReplacer("\r", " ", "\n", " ").Replace(r.ContentType)
	return fmt.Sprintf("HTTP %d\ncontent-type: %s\ntruncated: %t\n\n%s", r.Status, ct, r.Truncated, r.Body)
}

// ParseFileReply reads what FormatFileReply wrote.
func ParseFileReply(s string) (FileReply, error) {
	var r FileReply
	head, body, ok := strings.Cut(s, "\n\n")
	lines := strings.Split(head, "\n")
	if !ok || len(lines) != 3 {
		return r, errors.New("malformed file reply")
	}
	code, ok1 := strings.CutPrefix(lines[0], "HTTP ")
	ct, ok2 := strings.CutPrefix(lines[1], "content-type: ")
	tr, ok3 := strings.CutPrefix(lines[2], "truncated: ")
	status, err := strconv.Atoi(code)
	if !ok1 || !ok2 || !ok3 || err != nil {
		return r, errors.New("malformed file reply")
	}
	return FileReply{Status: status, ContentType: ct, Truncated: tr == "true", Body: []byte(body)}, nil
}
