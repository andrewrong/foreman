package services

import (
	"strings"
	"testing"
)

const nsBefore = `[services.web]
way = "host"
repo = "acme/web"
build = ["true"]
artifacts = ["bin"]
run = ["./bin/web"]
`

const nsBlock = `[services.job]
way = "install"
repo = "acme/job"
artifacts = ["job.py"]
install_dir = "/opt/tools/bin"
`

// test:config-propose-service-verifies-appended-result (D-467): ApplyEdit
// appends the block verbatim; CheckEdit accepts exactly "old config plus this
// service" and refuses any other result, a changed old service or a second one.
func TestConfigProposeServiceVerifiesAppendedResult(t *testing.T) {
	t.Parallel()
	e := Edit{Service: "job", Block: nsBlock, Reason: "r", Proposer: "p"}
	after, err := ApplyEdit(nsBefore, e)
	if err != nil {
		t.Fatal(err)
	}
	if after != nsBefore+"\n"+nsBlock {
		t.Fatalf("after:\n%s", after)
	}
	if err := CheckEdit("/h", nsBefore, after, e); err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"old service changed": strings.Replace(after, `"./bin/web"`, `"./bin/other"`, 1),
		"second service":      after + "\n[services.x]\nway = \"host\"\nrepo = \"acme/web\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./x\"]\n",
		"service missing":     nsBefore,
		"invalid install":     strings.Replace(after, `"/opt/tools/bin"`, `"bin"`, 1),
	} {
		if err := CheckEdit("/h", nsBefore, bad, e); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ApplyEdit(nsBefore, Edit{Service: "web", Block: strings.ReplaceAll(nsBlock, "job", "web"), Reason: "r"}); err == nil {
		t.Error("existing name accepted")
	}
}
