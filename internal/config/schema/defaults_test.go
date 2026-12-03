package schema

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// leafKeys lists the toml leaf keys of struct type t. A slice of tables
// (service, database) is one key; Duration is a leaf, not a table.
func leafKeys(t reflect.Type, prefix string, out map[string]bool) {
	for i := 0; i < t.NumField(); i++ {
		name := tomlName(t.Field(i))
		if name == "" {
			continue
		}
		ft := t.Field(i).Type
		if ft.Kind() == reflect.Struct {
			leafKeys(ft, prefix+name+".", out)
			continue
		}
		out[prefix+name] = true
	}
}

func sortedDiff(a, b map[string]bool) []string {
	var d []string
	for k := range a {
		if !b[k] {
			d = append(d, k)
		}
	}
	sort.Strings(d)
	return d
}

func TestConfigKeysMatchSchema(t *testing.T) {
	schemaKeys := map[string]map[string]bool{RuntimeFile: {}, RolesFile: {}, NotifyFile: {}, projectFileKey: {}}
	leafKeys(reflect.TypeOf(Runtime{}), "", schemaKeys[RuntimeFile])
	leafKeys(reflect.TypeOf(Notify{}), "", schemaKeys[NotifyFile])
	leafKeys(reflect.TypeOf(Role{}), "", schemaKeys[RolesFile])
	leafKeys(reflect.TypeOf(Project{}), "", schemaKeys[projectFileKey])

	// Roles: role.* and role.<name> rows both name a key of Role; the table
	// need not list every role x key pair (unlisted pairs are unset).
	tableKeys := map[string]map[string]bool{RuntimeFile: {}, RolesFile: {}, NotifyFile: {}, projectFileKey: {}}
	known := map[string]bool{}
	for _, n := range RoleNames() {
		known[n] = true
	}
	for _, r := range keyTable {
		set, ok := tableKeys[r.File]
		if !ok {
			t.Fatalf("row %q: unknown file %q", r.Key, r.File)
		}
		key := r.Key
		if r.File == RolesFile {
			parts := strings.SplitN(r.Key, ".", 3)
			if len(parts) != 3 || parts[0] != "role" || (parts[1] != "*" && !known[parts[1]]) {
				t.Fatalf("roles.toml row %q is not role.*.<key> or role.<known role>.<key>", r.Key)
			}
			key = parts[2]
		}
		set[key] = true
	}
	for file, sk := range schemaKeys {
		if d := sortedDiff(sk, tableKeys[file]); len(d) > 0 {
			t.Errorf("%s: schema keys missing from the keys table: %v", file, d)
		}
		if d := sortedDiff(tableKeys[file], sk); len(d) > 0 {
			t.Errorf("%s: keys table rows with no schema field: %v", file, d)
		}
	}
	// Every row's default parses into its field (applyDefault panics otherwise).
	Defaults()
	DefaultProject("x")
}

func TestConfigOwnerKeysRequired(t *testing.T) {
	// No files at all: every non-v2 owner key is listed, in one error.
	_, err := Load(t.TempDir())
	if err == nil {
		t.Fatal("Load without owner keys must fail")
	}
	want := []string{"runtime.toml: secrets_dir", "runtime.toml: parallel.workers"}
	for _, n := range RoleNames() {
		if n == "author" { // D-259: defaulted, so a roles.toml without an author section still starts
			continue
		}
		want = append(want, "roles.toml: role."+n+".timeout")
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error does not list %q:\n%v", w, err)
		}
	}
	if strings.Contains(err.Error(), "improve.") {
		t.Errorf("phase v2 keys must not be required:\n%v", err)
	}
	if strings.Contains(err.Error(), "projects/") {
		t.Errorf("project keys are required only for existing projects:\n%v", err)
	}

	// A project that exists must set its owner keys.
	home := t.TempDir()
	writeOwner(t, home, nil)
	write(t, home, "projects/demo.toml", "pii_mask = []\n")
	_, err = Load(home)
	if err == nil {
		t.Fatal("project without owner keys must fail")
	}
	for _, k := range []string{"repo_path", "github_repo", "default_branch", "l0"} {
		if !strings.Contains(err.Error(), "projects/demo.toml: "+k) {
			t.Errorf("error does not list project key %q:\n%v", k, err)
		}
	}

	// Setting them passes.
	write(t, home, "projects/demo.toml", "repo_path = \"/srv/example/demo\"\ngithub_repo = \"example/demo\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"test\", \"./...\"]]\n")
	e, err := Load(home)
	if err != nil {
		t.Fatalf("complete config rejected: %v", err)
	}
	if e.Runtime.Parallel.Workers != 2 || e.Runtime.Parallel.StepsPerRequirement != 1 {
		t.Errorf("parallel = %+v", e.Runtime.Parallel)
	}
}

// test:reviewer-turn-budget-default (D-155): the reviewer turn budget equals the harness
// default (60, D-157) from the keys table; other roles leave it unset (0).
func TestReviewerTurnBudgetDefault(t *testing.T) {
	roles := DefaultRoles()
	if got := roles["reviewer"].MaxTurns; got != 60 {
		t.Errorf("reviewer max_turns = %d, want 60", got)
	}
	if got := roles["coder"].MaxTurns; got != 0 {
		t.Errorf("coder max_turns = %d, want the harness default (0)", got)
	}
}

// test:deadline-config-defaults (D-153): the deadlines come from the keys
// table and the infra backoff ladder parses to the owner-approved values.
func TestDeadlineConfigDefaults(t *testing.T) {
	d := DefaultRuntime().Deadlines
	if d.QueuedAlert.D() != time.Hour || d.Rescue.D() != 30*time.Minute || d.AskReminder.D() != 4*time.Hour || d.ParkedReminder.D() != 24*time.Hour {
		t.Errorf("deadlines = %+v", d)
	}
	ladder, err := d.InfraLadder()
	want := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}
	if err != nil || !slices.Equal(ladder, want) {
		t.Errorf("ladder = %v, %v; want %v", ladder, err, want)
	}
	if DefaultRuntime().Limits.Infra != len(want) {
		t.Errorf("limits.infra = %d, want one per ladder step", DefaultRuntime().Limits.Infra)
	}
	if _, err := (Deadlines{InfraBackoff: "1m,soon"}).InfraLadder(); err == nil {
		t.Error("a bad ladder was accepted")
	}
}

// test:quota-fallback-default (D-173): run.quota_fallback comes from the keys
// table, is 30m, and a value outside [1m, 24h] is refused.
func TestQuotaFallbackDefault(t *testing.T) {
	rt := DefaultRuntime()
	if got := rt.Run.QuotaFallback.D(); got != 30*time.Minute {
		t.Errorf("run.quota_fallback = %v, want 30m", got)
	}
	rt.Run.QuotaFallback = Duration(48 * time.Hour)
	c := &checker{}
	c.run(rt.Run)
	if len(c.errs) == 0 {
		t.Error("48h was accepted")
	}
}

// test:quota-scarce-and-share-defaults (D-210, D-211): run.quota_scarce_for is
// 1h and a value above 24h is refused; a project's share is 1 unless set, and
// a share outside [1, 100] is refused.
func TestQuotaScarceAndShareDefaults(t *testing.T) {
	rt := DefaultRuntime()
	if got := rt.Run.QuotaScarceFor.D(); got != time.Hour {
		t.Errorf("run.quota_scarce_for = %v, want 1h", got)
	}
	rt.Run.QuotaScarceFor = Duration(48 * time.Hour)
	c := &checker{}
	c.run(rt.Run)
	if len(c.errs) == 0 {
		t.Error("48h was accepted")
	}
	p := DefaultProject("x")
	if p.Share != 1 {
		t.Errorf("default share = %d, want 1", p.Share)
	}
	for _, bad := range []int{0, 101, -3} {
		c := &checker{}
		c.rangeInt("share", bad, 1, 100)
		if len(c.errs) == 0 {
			t.Errorf("share %d was accepted", bad)
		}
	}
}

// test:pipeline-default-flow-is-blueprint (D-260): the keys table defaults new
// requirements to the blueprint flow, and a runtime.toml that sets the legacy
// flow fails to load with a message that says why.
func TestPipelineDefaultFlowIsBlueprint(t *testing.T) {
	if got := DefaultRuntime().Pipeline.DefaultFlow; got != "blueprint" {
		t.Errorf("default_flow = %q, want blueprint", got)
	}
	for flow, wantErr := range map[string]bool{"legacy": true, "blueprint": false} {
		home := t.TempDir()
		writeOwner(t, home, nil)
		p := filepath.Join(home, Dir, RuntimeFile)
		body, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		write(t, home, RuntimeFile, string(body)+"[pipeline]\ndefault_flow = \""+flow+"\"\n")
		_, err = Load(home)
		if wantErr != (err != nil) {
			t.Errorf("%s: Load err = %v", flow, err)
		}
		if err != nil && (!strings.Contains(err.Error(), "pipeline.default_flow") || !strings.Contains(err.Error(), "legacy flow was removed")) {
			t.Errorf("%s: unclear error: %v", flow, err)
		}
	}
}
