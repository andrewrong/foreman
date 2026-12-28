package draft

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/privguard/fake"
)

const fakeUsage = "usage: foreman draft fake [--keep <field>]... [--jsonl] <file|->"

// fakeCommand is `foreman draft fake` (D-666): it turns a real JSON or JSONL
// sample, from a file or stdin ("-"), into a faked one on stdout. The result is
// judged as `draft check` judges it before any of it is written, and no message
// repeats the input. Exit 1: no acceptable sample; 2: usage or file error.
func fakeCommand(judges func(home, project string) Judge, home string, stdin io.Reader, args []string, stdout, stderr io.Writer) int {
	var keep []string
	fs := flag.NewFlagSet("draft fake", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Func("keep", "a JSON field left unfaked", func(name string) error {
		keep = append(keep, name)
		return nil
	})
	jsonl := fs.Bool("jsonl", false, "one JSON value on each line")
	text := fs.Bool("text", false, "plain text")
	if fs.Parse(args) != nil || fs.NArg() != 1 || (*jsonl && *text) {
		fmt.Fprintln(stderr, fakeUsage)
		return 2
	}
	fail := func(code int, why string) int {
		fmt.Fprintf(stderr, "foreman draft fake: %s\n", why)
		return code
	}
	if *text {
		return fail(1, "--text is not available yet: text cannot be faked, give sample_unavailable with the reason instead")
	}
	var data []byte
	var err error
	if name := fs.Arg(0); name == "-" {
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(name)
	}
	if err != nil {
		return fail(2, err.Error())
	}
	if why := keepProblem(data, keep); why != "" {
		return fail(1, why)
	}
	out, err := fake.JSON(data, fake.Options{Keep: keep, JSONL: *jsonl})
	var refusal *fake.Refusal
	switch {
	case errors.As(err, &refusal):
		return fail(1, "cannot fake the input: "+strings.Join(refusal.Problems, ", "))
	case err != nil:
		return fail(1, "the input is not a JSON document; for one JSON value on each line give --jsonl")
	}
	if problems := SampleCheck(judges(home, ""))("output", model.Input{Sample: string(out), Keep: keep}); len(problems) > 0 {
		return fail(1, strings.Join(problems, "; "))
	}
	if _, err := stdout.Write(out); err != nil {
		return fail(2, err.Error())
	}
	return 0
}
