package draft

import (
	"flag"
	"fmt"
	"io"
	"os"
)

const fakeUsage = "usage: foreman draft fake [--keep <field>]... [--jsonl|--text] <file|->"

// fakeCommand is `foreman draft fake` (D-666): it turns a real sample, from a
// file or stdin ("-"), into a faked one on stdout. No generator is built in
// yet, so after reading the input it always fails: nothing on stdout, and no
// message repeats the input. Exit 1: cannot generate; 2: usage or file error.
func fakeCommand(stdin io.Reader, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("draft fake", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Func("keep", "a JSON field left unfaked", func(string) error { return nil })
	jsonl := fs.Bool("jsonl", false, "one JSON object per line")
	text := fs.Bool("text", false, "plain text")
	if fs.Parse(args) != nil || fs.NArg() != 1 || (*jsonl && *text) {
		fmt.Fprintln(stderr, fakeUsage)
		return 2
	}
	if *text {
		fmt.Fprintln(stderr, "foreman draft fake: --text is not available in this build")
		return 1
	}
	var err error
	if name := fs.Arg(0); name == "-" {
		_, err = io.Copy(io.Discard, stdin) // drain the pipe
	} else {
		_, err = os.ReadFile(name)
	}
	if err != nil {
		fmt.Fprintf(stderr, "foreman draft fake: %v\n", err)
		return 2
	}
	fmt.Fprintln(stderr, "foreman draft fake: this build cannot generate faked samples yet; nothing was written")
	return 1
}
