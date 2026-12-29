package onboard

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

func cleanFiles() map[string]string {
	return map[string]string{"go.mod": "module x\n", "a.go": "", "mise.toml": "x"}
}

const prWorkflow = "on:\n  pull_request:\n  push:\n    branches: [main]\njobs:\n  j:\n    steps:\n      - run: gitleaks detect\n"

// bTarget is a target whose S3 and S6 inputs are all good; a test breaks one
// input at a time.
func bTarget(t *testing.T, files map[string]string, project string) ObTarget {
	t.Helper()
	tgt := admissionTarget(t, admissionProbe(treeOf(files)), project)
	tgt.Workflows = func(context.Context) (map[string]string, error) { return map[string]string{"ci.yml": prWorkflow}, nil }
	tgt.CIGaps = func(context.Context) (string, int, error) { return "ok", 0, nil }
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

// test:admission-s3-ci-gate (D-323 S3, D-681): CI gaps and no PR-triggered CI
// fail S3 (a new project is not served; an onboarded one only warns with the
// deadline); CI files that cannot be read only warn; a good project passes.
func TestAdmissionS3CiGate(t *testing.T) {
	ctx := context.Background()
	t0 := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	o := admissionDB(t, clock.NewFake(t0))

	good := bTarget(t, cleanFiles(), "good")
	if s3 := check(t, o, good)["S3"]; s3.Status != ObPass || !o.Served("good") {
		t.Fatalf("a project with CI coverage and a PR trigger: S3 %+v served %v", s3, o.Served("good"))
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

// test:admission-s6-warns-non-noreply-identity (D-681): S6 is the session git
// identity alone: a non-noreply address warns, is an owner item told once and
// never stops the project.
func TestAdmissionS6WarnsNonNoreplyIdentity(t *testing.T) {
	o := admissionDB(t, clock.NewFake(time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)))
	tgt := bTarget(t, cleanFiles(), "w")
	tgt.SessionEmail = "me@example.com"
	var told []string
	tgt.NotifyMain = func(_ context.Context, text string) { told = append(told, text) }
	res := check(t, o, tgt)
	if r := res["S6"]; r.Status != ObWarn || !strings.Contains(r.Detail, "noreply") || !o.Served("w") {
		t.Errorf("S6 = %+v served %v, want a warning that does not stop the project", r, o.Served("w"))
	}
	if lines := strings.Join(o.Lines(), "\n"); !strings.Contains(lines, "需 owner 处理") {
		t.Errorf("status lacks the owner item:\n%s", lines)
	}
	check(t, o, tgt)
	if len(told) != 1 || !strings.Contains(told[0], "noreply") {
		t.Fatalf("owner notes = %q, want exactly one naming noreply", told)
	}
	if res = check(t, o, bTarget(t, cleanFiles(), "c")); res["S6"].Status != ObPass {
		t.Errorf("clean project: S6 %+v", res["S6"])
	}
}
