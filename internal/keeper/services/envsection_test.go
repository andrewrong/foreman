package services

import (
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

const inlineBase = `# top comment
[services.api]
way = "host"   # how
repo = "acme/api"
build = ["make"]
artifacts = ["bin"]
run = ["./bin/api"]
env = { LOG_LEVEL = "info", DSN_OPTS = "a=b&c=d, e", PORT = 8080, DEBUG = true, PATHS = ["x", "y}"], RATIO = 0.5 }  # env note
keep = 5

# web comment
[services.web]
way = "host"
repo = "acme/web"
build = ["make"]
artifacts = ["bin"]
run = ["./bin/web"]
env = { MODE = "fast" }
`

const dottedBase = `[services.api]
way = "host"
repo = "acme/api"
build = ["make"]
artifacts = ["bin"]
run = ["./bin/api"]
env.LOG_LEVEL = "info"   # level
keep = 5
env.PORT = "8080"
env.URL = "http://h/?a=b"

# web comment
[services.web]
way = "host"
repo = "acme/web"
build = ["make"]
artifacts = ["bin"]
run = ["./bin/web"]
`

func decodeAny(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if _, err := toml.Decode(s, &m); err != nil {
		t.Fatalf("decode: %v\n%s", err, s)
	}
	return m
}

// wantPlus is old decoded with env[key] = value on service svc.
func wantPlus(t *testing.T, old, svc, key, value string) map[string]any {
	t.Helper()
	m := decodeAny(t, old)
	s := m["services"].(map[string]any)[svc].(map[string]any)
	env, _ := s["env"].(map[string]any)
	if env == nil {
		env = map[string]any{}
		s["env"] = env
	}
	env[key] = value
	return m
}

// test:config-edit-converts-inline-env-to-section (D-460): an inline env is
// rewritten as a standalone section, every key, value and type kept, the new
// key applied, everything else byte-identical.
func TestConfigEditConvertsInlineEnvToSection(t *testing.T) {
	t.Parallel()
	e := Edit{Service: "api", Key: "env.MODE", Value: "fast", Reason: "r"}
	out, err := ApplyEdit(inlineBase, e)
	if err != nil {
		t.Fatalf("ApplyEdit: %v", err)
	}
	if !reflect.DeepEqual(decodeAny(t, out), wantPlus(t, inlineBase, "api", "MODE", "fast")) {
		t.Fatalf("decoded config differs from old plus the key:\n%s", out)
	}
	// (non-string env values are kept as written; services.Parse itself only takes strings)
	// the section sits right after the service's own table; the rest is untouched
	want := strings.Replace(inlineBase, `env = { LOG_LEVEL = "info", DSN_OPTS = "a=b&c=d, e", PORT = 8080, DEBUG = true, PATHS = ["x", "y}"], RATIO = 0.5 }  # env note
keep = 5
`, "keep = 5\n\n[services.api.env]  # env note\n"+
		"LOG_LEVEL = \"info\"\nDSN_OPTS = \"a=b&c=d, e\"\nPORT = 8080\nDEBUG = true\nPATHS = [\"x\", \"y}\"]\nRATIO = 0.5\nMODE = \"fast\"\n", 1)
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
	// replacing an existing key of the converted env works too
	out2, err := ApplyEdit(inlineBase, Edit{Service: "api", Key: "env.LOG_LEVEL", Value: "debug", Reason: "r"})
	if err != nil || !strings.Contains(out2, "LOG_LEVEL = \"debug\"\nDSN_OPTS") || strings.Count(out2, "LOG_LEVEL") != 1 {
		t.Fatalf("replace in converted env: %v\n%s", err, out2)
	}
}

// test:config-edit-converts-dotted-env-to-section (D-460)
func TestConfigEditConvertsDottedEnvToSection(t *testing.T) {
	t.Parallel()
	e := Edit{Service: "api", Key: "env.MODE", Value: "fast", Reason: "r"}
	out, err := ApplyEdit(dottedBase, e)
	if err != nil {
		t.Fatalf("ApplyEdit: %v", err)
	}
	if !reflect.DeepEqual(decodeAny(t, out), wantPlus(t, dottedBase, "api", "MODE", "fast")) {
		t.Fatalf("decoded config differs:\n%s", out)
	}
	if err := CheckEdit("/h", dottedBase, out, e); err != nil {
		t.Fatalf("CheckEdit: %v", err)
	}
	want := strings.Replace(dottedBase, "env.LOG_LEVEL = \"info\"   # level\nkeep = 5\nenv.PORT = \"8080\"\nenv.URL = \"http://h/?a=b\"\n",
		"keep = 5\n\n[services.api.env]\nLOG_LEVEL = \"info\"   # level\nPORT = \"8080\"\nURL = \"http://h/?a=b\"\nMODE = \"fast\"\n", 1)
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// test:config-edit-existing-section-unchanged-behaviour (D-460): a standalone
// env section, or no env at all, is edited exactly as before.
func TestConfigEditExistingSectionUnchangedBehaviour(t *testing.T) {
	t.Parallel()
	out, err := ApplyEdit(editBase, Edit{Service: "api", Key: "env.MODE", Value: "fast", Reason: "r"})
	if err != nil || !strings.Contains(out, "LOG_LEVEL = \"info\"\nMODE = \"fast\"") {
		t.Fatalf("existing section: %v\n%s", err, out)
	}
	out, err = ApplyEdit(editBase, Edit{Service: "web", Key: "env.MODE", Value: "fast", Reason: "r"})
	if err != nil || !strings.HasSuffix(out, "[services.web.env]\nMODE = \"fast\"\n") {
		t.Fatalf("no env: %v\n%s", err, out)
	}
}

// test:config-edit-refuses-when-reparse-differs (D-460): a layout the rewrite
// cannot convert exactly (a multi-line inline env) or a rewrite whose decoded
// result is not old plus the one key is refused, never written.
func TestConfigEditRefusesWhenReparseDiffers(t *testing.T) {
	t.Parallel()
	e := Edit{Service: "api", Key: "env.MODE", Value: "fast", Reason: "r"}
	multi := strings.Replace(inlineBase, `env = { LOG_LEVEL = "info", DSN_OPTS = "a=b&c=d, e", PORT = 8080, DEBUG = true, PATHS = ["x", "y}"], RATIO = 0.5 }  # env note`,
		"env = {\n  A = \"1\",\n  B = \"2\",\n}", 1)
	if out, err := ApplyEdit(multi, e); err == nil {
		t.Fatalf("converted a multi-line inline env:\n%s", out)
	}
	// the guard itself: a rewrite that drops a key, changes a type or edits another service fails
	good, err := ApplyEdit(inlineBase, e)
	if err != nil {
		t.Fatal(err)
	}
	for name, bad := range map[string]string{
		"dropped key":  strings.Replace(good, "PORT = 8080\n", "", 1),
		"changed type": strings.Replace(good, "PORT = 8080", `PORT = "8080"`, 1),
		"other svc":    strings.Replace(good, `MODE = "fast" }`, `MODE = "slow" }`, 1),
		"wrong value":  strings.Replace(good, `MODE = "fast"`+"\n", `MODE = "slow"`+"\n", 1),
	} {
		if err := verifyEnvEdit(inlineBase, bad, e); err == nil {
			t.Errorf("%s: guard accepted a differing reparse", name)
		}
	}
	if err := verifyEnvEdit(inlineBase, good, e); err != nil {
		t.Errorf("guard refused the right rewrite: %v", err)
	}
}

// test:config-edit-env-references-stay-verbatim (D-460): keeper never expands
// env values (Parse keeps the text, supervise passes it on), so a path into
// the secrets directory, a ${...} or file: style reference, a literal string
// and an escaped string must come out of the conversion as the same text, and
// keeper's resolved env (Parse) is identical before and after, plus the new key.
// The referenced files are never read.
func TestConfigEditEnvReferencesStayVerbatim(t *testing.T) {
	t.Parallel()
	entries := []string{
		`TOKEN_FILE = "/srv/keeper/secrets/api.token"`,
		`REF = "${KEEPER_SECRETS}/db.env"`,
		`FILE_REF = "file:/srv/keeper/secrets/x.pem"`,
		`HOME_REF = "$HOME/.cache/x"`,
		`LIT = 'C:\keep\literal ${X}'`,
		`ESC = "tab\there \"q\" \u00e9"`,
		`PLAIN = "a"`,
	}
	head := "[services.api]\nway = \"host\"\nrepo = \"acme/api\"\nbuild = [\"make\"]\nartifacts = [\"bin\"]\nrun = [\"./bin/api\"]\n"
	inline := head + "env = { " + strings.Join(entries, ", ") + " }\n"
	dotted := head + "env." + strings.Join(entries, "\nenv.") + "\n"
	for name, base := range map[string]string{"inline": inline, "dotted": dotted} {
		e := Edit{Service: "api", Key: "env.MODE", Value: "fast", Reason: "r"}
		out, err := ApplyEdit(base, e)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, en := range entries {
			if !strings.Contains(out, "\n"+en+"\n") {
				t.Errorf("%s: entry %q not kept verbatim:\n%s", name, en, out)
			}
		}
		before, err := Parse("/h", base)
		if err != nil {
			t.Fatalf("%s: parse before: %v", name, err)
		}
		after, err := Parse("/h", out)
		if err != nil {
			t.Fatalf("%s: parse after: %v", name, err)
		}
		want := map[string]string{}
		for k, v := range before["api"].Env {
			want[k] = v
		}
		want["MODE"] = "fast"
		if !reflect.DeepEqual(after["api"].Env, want) {
			t.Errorf("%s: resolved env differs:\n got %v\nwant %v", name, after["api"].Env, want)
		}
		if before["api"].Env["REF"] != "${KEEPER_SECRETS}/db.env" {
			t.Errorf("%s: premise broken, Parse expanded the reference: %q", name, before["api"].Env["REF"])
		}
	}
}
