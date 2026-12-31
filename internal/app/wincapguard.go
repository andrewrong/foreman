package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/harness/agy"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
)

// agyHosts is all the Agy CLI may talk to (D-711): Google's APIs and sign-in.
func agyHosts() []string { return []string{"*.googleapis.com", "accounts.google.com"} }

// checkPrompt is what a prompt passes before it leaves (D-711); no waiver
// counts.
func checkPrompt(cfg Config, project, text string) error {
	scanner, _ := cfg.Leaks.(leaks.Scanner) // anything else: the default one
	return leaks.PromptCheck{Terms: TermsPath(cfg.Home), Projects: ProjectTermsPath(cfg.Home, "*"), Project: project,
		Own: cfg.OwnSecrets(), Scanner: scanner}.Check(text)
}

// agyBox runs the Agy CLI under srt, where it reaches nothing but the call's
// own directory and the login (D-711).
type agyBox struct{ cfg Config }

// Run implements agy.Box.
func (b agyBox) Run(ctx context.Context, c agy.Call) error {
	program, err := exec.LookPath(c.Program)
	if err != nil {
		return err
	}
	if program, err = filepath.Abs(program); err != nil {
		return err
	}
	l, err := newLauncher(b.cfg)
	if err != nil {
		return err
	}
	owner, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("no owner home to keep out of the sandbox: %w", err)
	}
	if err := policy.DedicatedHome(c.Login, owner, b.cfg.Home, b.cfg.SecretsDir); err != nil {
		return err
	}
	p, err := l.Confined(ctx, policy.Confined{Program: program, Home: c.Home, Scratch: c.Scratch, Shared: c.Shared, Hosts: agyHosts()}, c.Args, launch.IO{Stdin: c.Stdin, Stdout: c.Stdout, Stderr: c.Stderr})
	if err != nil {
		return err
	}
	exit, err := p.Wait()
	// What the CLI left running in its group ends with the call; usually there
	// is nothing to end.
	_ = p.Kill()
	if err == nil && exit.Code != 0 {
		err = fmt.Errorf("exit status %d", exit.Code)
	}
	return err
}
