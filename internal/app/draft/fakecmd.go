package draft

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/privguard/fake"
)

const fakeUsage = "usage: foreman draft fake [--keep <field>]... [--jsonl|--text] <file|->"

// fakeCommand is `foreman draft fake` (D-666, D-669): it turns a real JSON,
// JSONL or text sample, from a file or stdin ("-"), into a faked one on stdout. The result is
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
	if fs.Parse(args) != nil || fs.NArg() != 1 || (*text && (*jsonl || len(keep) > 0)) {
		fmt.Fprintln(stderr, fakeUsage)
		return 2
	}
	fail := func(code int, why string) int {
		fmt.Fprintf(stderr, "foreman draft fake: %s\n", why)
		return code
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
	out, why := fakeSample(data, keep, *jsonl, *text)
	if why != "" {
		return fail(1, why)
	}
	if problems := SampleCheck(judges(home, ""))("output", model.Input{Sample: string(out), Keep: keep}); len(problems) > 0 {
		return fail(1, strings.Join(problems, "; "))
	}
	if _, err := stdout.Write(out); err != nil {
		return fail(2, err.Error())
	}
	if *text {
		fmt.Fprintf(stderr, "foreman draft fake: note: %s\n", namesWarning)
	}
	return 0
}

// fakeSample fakes data, or says why it cannot without repeating any of it.
func fakeSample(data []byte, keep []string, jsonl, text bool) ([]byte, string) {
	var out []byte
	var err error
	switch {
	case !text:
		if why := keepProblem(data, keep); why != "" {
			return nil, why
		}
		out, err = fake.JSON(data, fake.Options{Keep: keep, JSONL: jsonl})
	case !utf8.Valid(data):
		return nil, "the input is not UTF-8 text"
	case validate.SampleFormat(string(data)) != "txt":
		return nil, "the input is JSON: run without --text (with --jsonl for one value on each line)"
	case jsonInText.Match(data):
		return nil, holdsJSON
	default:
		out, err = fake.Text(data, fake.Options{})
	}
	var refusal *fake.Refusal
	switch {
	case errors.As(err, &refusal):
		return nil, "cannot fake the input: " + strings.Join(refusal.Problems, ", ")
	case err != nil && text:
		return nil, "the text could not be faked"
	case err != nil:
		return nil, "the input is not a JSON document; for one JSON value on each line give --jsonl, for other text --text"
	}
	return out, ""
}
