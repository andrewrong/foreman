package recover

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func cleanFiles() map[string]string {
	return map[string]string{"go.mod": "module x\n", "a.go": "", "mise.toml": "x", "AGENTS.md": ""}
}

const prWorkflow = "on:\n  pull_request:\n  push:\n    branches: [main]\njobs:\n  j:\n    steps:\n      - run: gitleaks detect\n"

// bTarget is a target whose S3, S5 and S6 inputs are all good; a test breaks
// one input at a time.
func bTarget(t *testing.T, files map[string]string, project string) ObTarget {
	t.Helper()
	tgt := admissionTarget(t, admissionProbe(treeOf(files), model.Hygiene{OK: true, Known: true}), project)
	tgt.Workflows = func(context.Context) (map[string]string, error) { return map[string]string{"ci.yml": prWorkflow}, nil }
	tgt.CIGaps = func(context.Context) (string, int, error) { return "ok", 0, nil }
	tgt.Protection = func(context.Context) (bool, []string, error) { return true, []string{"test"}, nil }
	tgt.TokenProbe = func(context.Context) error { return nil }
	tgt.SessionEmail = "session@users.noreply.example"
	return tgt
}

func check(t *testing.T, o *Onboarding, tgt ObTarget) map[string]ObResult {
	t.Helper()
	res, err := o.Check(context.Background(), tgt)
	if err != nil {
		t.Fatal(err)
	}
	return byID(res)
}

// test:admission-s3-required-checks-unreadable-warns (D-323 S3): CI gaps, no
// PR-triggered CI and an empty required-checks set fail S3 (a new project is
// not served; an onboarded one only warns with the deadline); branch
// protection that cannot be read (token without rights) only warns and never
// fails, and a good project passes.
func TestAdmissionS3RequiredChecksUnreadableWarns(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	o := admissionDB(t, clock.NewFake(t0))

	good := bTarget(t, cleanFiles(), "good")
	if s3 := check(t, o, good)["S3"]; s3.Status != ObPass || !o.Served("good") {
		t.Fatalf("a project with CI coverage, a PR trigger and required checks: S3 %+v served %v", s3, o.Served("good"))
	}

	cases := []struct {
		name   string
		break_ func(*ObTarget)
		status string
		want   string
	}{
		{"gaps", func(t *ObTarget) {
			t.CIGaps = func(context.Context) (string, int, error) { return "缺 job lint", 2, nil }
		}, ObFail, "缺 job lint"},
		{"no-pr-trigger", func(t *ObTarget) {
			t.Workflows = func(context.Context) (map[string]string, error) {
				return map[string]string{"ci.yml": "on: push\njobs:\n  j:\n    steps:\n      - run: gitleaks detect\n"}, nil
			}
		}, ObFail, "PR"},
		{"empty-required-checks", func(t *ObTarget) {
			t.Protection = func(context.Context) (bool, []string, error) { return true, nil, nil }
		}, ObFail, "必需状态检查"},
		{"protection-unreadable", func(t *ObTarget) {
			t.Protection = func(context.Context) (bool, []string, error) { return false, nil, nil }
		}, ObWarn, "读不到"},
		{"protection-error", func(t *ObTarget) {
			t.Protection = func(context.Context) (bool, []string, error) { return false, nil, errors.New("boom") }
		}, ObWarn, "boom"},
		{"workflows-unreadable", func(t *ObTarget) {
			t.CIGaps = func(context.Context) (string, int, error) { return "", 0, errors.New("parse error") }
		}, ObWarn, "parse error"},
	}
	for _, c := range cases {
		fresh := bTarget(t, cleanFiles(), "n-"+c.name)
		c.break_(&fresh)
		s3 := check(t, o, fresh)["S3"]
		if s3.Status != c.status || !strings.Contains(s3.Detail, c.want) {
			t.Errorf("%s: new project S3 = %s %q, want %s naming %q", c.name, s3.Status, s3.Detail, c.status, c.want)
		}
		if served := o.Served("n-" + c.name); served != (c.status != ObFail) {
			t.Errorf("%s: new project served = %v with S3 %s", c.name, served, c.status)
		}

		if err := o.markOnboarded(ctx, "o-"+c.name, t0.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		old := bTarget(t, cleanFiles(), "o-"+c.name)
		c.break_(&old)
		s3 = check(t, o, old)["S3"]
		if s3.Status == ObFail || !o.Served("o-"+c.name) {
			t.Errorf("%s: onboarded project S3 = %s served %v, want only a warning", c.name, s3.Status, o.Served("o-"+c.name))
		}
		if c.status == ObFail && !strings.Contains(s3.Detail, "2027-02-09") {
			t.Errorf("%s: onboarded S3 warning lacks the deadline: %q", c.name, s3.Detail)
		}
	}
}

// test:admission-branch-protection-not-applicable (D-327): a repository whose
// plan has no branch protection (ErrProtectionNA) is reported as not
// applicable in S3 and S6 with the fixed Chinese text, lists no owner action,
// notifies nobody and does not make S3 or S6 unmet; a refused credential keeps
// its owner action.
func TestAdmissionBranchProtectionNotApplicable(t *testing.T) {
	o := admissionDB(t, clock.NewFake(time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)))
	var told []string
	na := bTarget(t, cleanFiles(), "na")
	na.Protection = func(context.Context) (bool, []string, error) { return false, nil, ErrProtectionNA }
	na.NotifyOwner = func(_ context.Context, text string) { told = append(told, text) }
	res := check(t, o, na)
	const text = "私有仓库在当前 GitHub 套餐下没有分支保护，由 foreman 合并前核对 CI 代替"
	for _, id := range []string{"S3", "S6"} {
		r := res[id]
		if r.Status != ObPass || !strings.Contains(r.Detail, "不适用") || !strings.Contains(r.Detail, text) {
			t.Errorf("%s = %s %q, want pass naming 不适用 and %q", id, r.Status, r.Detail, text)
		}
		if strings.Contains(r.Detail, "未知") || strings.Contains(r.Detail, "读不到") {
			t.Errorf("%s still reports the protection as unknown: %q", id, r.Detail)
		}
	}
	if !o.Served("na") || len(told) != 0 {
		t.Errorf("served %v, owner told %q, want served and silent", o.Served("na"), told)
	}
	for _, l := range o.Lines() {
		if strings.Contains(l, "S3") || strings.Contains(l, "S6") || strings.Contains(l, "分支保护") || strings.Contains(l, "分支规则") {
			t.Errorf("status line for a not-applicable item: %s", l)
		}
	}
	report := o.Report("na")
	if !strings.Contains(report, text) || strings.Contains(report, "给 token 读分支保护的权限") || strings.Contains(report, "开启分支保护") {
		t.Errorf("report lacks the not-applicable text or lists an owner action:\n%s", report)
	}

	denied := bTarget(t, cleanFiles(), "denied")
	denied.Protection = func(context.Context) (bool, []string, error) { return false, nil, nil }
	res = check(t, o, denied)
	if res["S3"].Status != ObWarn || res["S6"].Status != ObWarn {
		t.Errorf("unreadable protection: S3 %s S6 %s, want warn as before", res["S3"].Status, res["S6"].Status)
	}
}

// test:admission-s5-s6-warn-only-owner-items (D-323 S5, S6, auto_requirement
// owner items): S5 (a service without name or log_path) and S6 (no AGENTS.md
// or CLAUDE.md, failed token probe, non-noreply session identity, unknown
// branch rules) only warn, never stop the project; the items only the owner
// can fix are listed for the owner (status lines and one notification) and
// never go into a requirement, while the AGENTS.md gap does.
func TestAdmissionS5S6WarnOnlyOwnerItems(t *testing.T) {
	o := admissionDB(t, clock.NewFake(time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)))

	files := cleanFiles()
	delete(files, "AGENTS.md")
	tgt := bTarget(t, files, "w")
	tgt.Services = []ServiceInfo{{Name: "api", LogPath: "/var/log/api.log"}, {Name: "", LogPath: ""}}
	tgt.TokenProbe = func(context.Context) error { return errors.New("403 forbidden") }
	tgt.SessionEmail = "me@example.com"
	tgt.Protection = func(context.Context) (bool, []string, error) { return false, nil, nil }
	var sent []model.AdmissionFinding
	tgt.Rectify = func(_ context.Context, fs []model.AdmissionFinding) { sent = fs }
	var told []string
	tgt.NotifyOwner = func(_ context.Context, text string) { told = append(told, text) }

	res := check(t, o, tgt)
	for _, id := range []string{"S5", "S6"} {
		if r := res[id]; r.Status != ObWarn {
			t.Errorf("%s = %s %q, want warn", id, r.Status, r.Detail)
		}
	}
	if !o.Served("w") {
		t.Error("S5 and S6 warnings must not stop the project")
	}
	s6 := res["S6"].Detail
	for _, want := range []string{"AGENTS.md", "token", "noreply", "分支"} {
		if !strings.Contains(s6, want) {
			t.Errorf("S6 detail lacks %q: %s", want, s6)
		}
	}

	// The requirement gets only what a development session can fix.
	if len(sent) != 1 || sent[0].Std != "S6" || !strings.Contains(sent[0].Reason, "AGENTS.md") || sent[0].Owner {
		t.Errorf("rectification items = %+v, want the AGENTS.md gap only", sent)
	}
	// The owner gets the rest, in status and in one message.
	lines := strings.Join(o.Lines(), "\n")
	var ownerLines []string
	for _, l := range o.Lines() {
		if strings.Contains(l, "需 owner 处理") {
			ownerLines = append(ownerLines, l)
		}
	}
	owned := strings.Join(ownerLines, "\n")
	for _, want := range []string{"S5", "token", "noreply"} {
		if !strings.Contains(owned, want) {
			t.Errorf("owner status lines lack %q:\n%s", want, lines)
		}
	}
	if strings.Contains(owned, "AGENTS.md") {
		t.Errorf("the AGENTS.md gap is a development-session item, not an owner item:\n%s", owned)
	}
	if len(told) != 1 || !strings.Contains(told[0], "S5") {
		t.Fatalf("owner notifications = %q, want exactly one naming S5", told)
	}
	check(t, o, tgt) // the same owner items again: told once
	if len(told) != 1 {
		t.Errorf("unchanged owner items were notified again: %d messages", len(told))
	}

	// A project without services skips S5; with everything in place both pass.
	clean := bTarget(t, cleanFiles(), "c")
	res = check(t, o, clean)
	if res["S5"].Status != ObPass || res["S6"].Status != ObPass {
		t.Errorf("clean project: S5 %+v S6 %+v", res["S5"], res["S6"])
	}
}
