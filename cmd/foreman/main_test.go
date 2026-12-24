package main

import (
	"bytes"
	"testing"
)

const wantUsage = "usage: foreman version | daemon | status | resume <req> [--reason <text>] | continue <req> [--reason <text>] | cancel <req> | answer <Q-id> <option-id> [--reason <text>] | asks | note <text> | note list | note done <id> | resume-all | req add <project> <title> | req after add|rm <req> <prereq>... | req priority <req> <P0..P3> | onboard <project> | onboard rehearse <project> | keeper | deploy <service> [commit] | restart <service> | stop <service> | start <service> | logs <service> [--tail N] [--since D] | result check <result.json> | runs waste [--since 24h] | runs time <req> | verify [--full] [--plan] | cpu [--weight auto|light|medium|heavy] -- <command> [args...] | hook pre-commit | draft check <file>... | draft submit <file> | config check [--services <file>] | config propose <service> <key> <value> --reason <text> [--by <name>] | config propose-service <name> --file <toml> --reason <text> [--by <name>] | config proposal <id> | source fetch <owner/repo> --dir <path> | prod [--as <name>] <project> list|log|sql|http|audit | ship [--dry-run] [--check [--with <branch>]...] [--no-deploy] [--only-deploy] [--skip size|deadcode|advisor] [--no-red-check <branch>] <branch>... | worktree sweep [--repo <dir>] [--under <subdir>] [--idle <duration>] [--apply] | privguard scan <dir> | web | window add <id> | window <id> [-c] | window note <id> <text|-> | window list\n"

func TestRun(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"version", []string{"version"}, 0, "foreman dev\n", ""},
		{"no args", nil, 2, "", wantUsage},
		{"unknown", []string{"bogus"}, 2, "", wantUsage},
		{"daemon extra arg", []string{"daemon", "x"}, 2, "", "usage: foreman daemon [--tick <duration>] [--lock-wait <duration>]\n"},
		{"daemon zero tick", []string{"daemon", "--tick", "0s"}, 2, "", "usage: foreman daemon [--tick <duration>] [--lock-wait <duration>]\n"},
		{"version extra arg", []string{"version", "x"}, 2, "", wantUsage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var out, errb bytes.Buffer
			code := run(tt.args, &out, &errb)
			if code != tt.wantCode {
				t.Errorf("code = %d, want %d", code, tt.wantCode)
			}
			if out.String() != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", out.String(), tt.wantStdout)
			}
			if errb.String() != tt.wantStderr {
				t.Errorf("stderr = %q, want %q", errb.String(), tt.wantStderr)
			}
		})
	}
}
