package services

import (
	"io/fs"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

const hostHead = "way = \"host\"\nrepo = \"acme/api\"\nbuild = [\"make\"]\nartifacts = [\"bin\"]\nrun = [\"./bin/api\"]\n"

// trickyEnv is the values a move must carry byte for byte.
func trickyEnv() map[string]string {
	return map[string]string{
		"SPACES":   "  lead and trail  ",
		"EQUALS":   "a=b=c",
		"HASH":     "x # not a comment",
		"QUOTES":   `say "hi" and 'bye'`,
		"WRAPPED":  `"quoted"`,
		"COLONS":   "http://h:8080/p?a=1&b=2",
		"COMMAS":   "a,b,c",
		"UNICODE":  "密钥目录=/数据/ü",
		"EMPTY":    "",
		"BACKSL":   `C:\dir\n`,
		"DOLLAR":   "${NOT_EXPANDED} $HOME",
		"SECRETS":  "/srv/secrets/dir",
		"DOTENV":   "/srv/lab/.env",
		"_LEADING": "v",
	}
}

// test:env-file-parses-same-as-inline (D-461): the same variables written as an
// inline table or in an env_file give the same resolved Env; a relative path
// resolves against the config dir.
func TestEnvFileParsesSameAsInline(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	body, err := RenderEnvFile(trickyEnv())
	if err != nil {
		t.Fatal(err)
	}
	testkit.WriteFile(t, filepath.Join(home, "config", "env", "api.env"), body)
	testkit.WriteFile(t, filepath.Join(home, "elsewhere.env"), "ABS=1\n")
	text := "[services.api]\n" + hostHead + "env_file = \"env/api.env\"\n\n[services.abs]\n" + hostHead + "env_file = \"" + filepath.Join(home, "elsewhere.env") + "\"\n"
	m, err := Parse(home, text)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(m["api"].Env, trickyEnv()) || m["abs"].Env["ABS"] != "1" {
		t.Fatalf("resolved env: %v %v", m["api"].Env, m["abs"].Env)
	}
	inline := "[services.api]\n" + hostHead + "env = { A = \"1\", B = \"x y\" }\n"
	testkit.WriteFile(t, filepath.Join(home, "config", "env", "p.env"), "A=1\nB=x y\n")
	file := "[services.api]\n" + hostHead + "env_file = \"env/p.env\"\n"
	a, err1 := Parse(home, inline)
	b, err2 := Parse(home, file)
	if err1 != nil || err2 != nil || !maps.Equal(a["api"].Env, b["api"].Env) {
		t.Fatalf("inline %v %v, file %v %v", a, err1, b, err2)
	}
}

// test:env-file-round-trips-values (D-461)
func TestEnvFileRoundTripsValues(t *testing.T) {
	t.Parallel()
	body, err := RenderEnvFile(trickyEnv())
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseEnvFile(body)
	if err != nil || !maps.Equal(got, trickyEnv()) {
		t.Fatalf("round trip: %v\n%v\n%s", err, got, body)
	}
	if !strings.Contains(body, "SPACES=  lead and trail  \n") || !strings.Contains(body, "WRAPPED=\"quoted\"\n") {
		t.Fatalf("values must be written raw:\n%s", body)
	}
	for _, bad := range []map[string]string{{"A": "x\ny"}, {"A": "x\ry"}, {"A": "x\x00y"}, {"A B": "v"}, {"1A": "v"}, {"": "v"}} {
		if _, err := RenderEnvFile(bad); err == nil {
			t.Errorf("rendered something that cannot round trip: %q", bad)
		}
	}
}

// test:env-file-refuses-bad-input (D-461): both forms, a missing, duplicated or
// malformed file fail Parse (and so foreman config check), and the message never
// carries a value.
func TestEnvFileRefusesBadInput(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	testkit.WriteFile(t, filepath.Join(home, "config", "dup.env"), "A=sekret1\nA=sekret2\n")
	testkit.WriteFile(t, filepath.Join(home, "config", "junk.env"), "A=ok\nexport B=sekret3\n")
	testkit.WriteFile(t, filepath.Join(home, "config", "crlf.env"), "A=sekret4\r\n")
	testkit.WriteFile(t, filepath.Join(home, "config", "ok.env"), "A=1\n")
	for name, c := range map[string]struct{ extra, want string }{
		"both":    {"env_file = \"ok.env\"\nenv = { A = \"2\" }\n", "exclusive"},
		"missing": {"env_file = \"nope.env\"\n", "nope.env"},
		"dup":     {"env_file = \"dup.env\"\n", "duplicate"},
		"junk":    {"env_file = \"junk.env\"\n", "line 2"},
		"crlf":    {"env_file = \"crlf.env\"\n", "CR"},
		"empty":   {"env_file = \"\"\n", ""},
	} {
		_, err := Parse(home, "[services.api]\n"+hostHead+c.extra)
		if name == "empty" { // an empty path is just "not set"
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "sekret") {
			t.Errorf("%s: err %v, want %q and no value", name, err, c.want)
		}
	}
	m, err := Parse(home, "[services.api]\n"+hostHead+"[services.api.env]\nA = \"2\"\n")
	if err != nil || m["api"].Env["A"] != "2" {
		t.Fatalf("the inline form still parses: %v %v", m, err)
	}
}

const splitBase = "# top\n[services.api]\n" + hostHead + "%ENV%keep = 5\n\n# web comment\n[services.web]\n" + hostHead + "env = { MODE = \"fast\" }\n"

func splitText(env string) string { return strings.Replace(splitBase, "%ENV%", env, 1) }

// overlay serves the planned env file at its resolved path and nothing else.
func overlay(home string, p EnvMove) func(string) ([]byte, error) {
	return func(path string) ([]byte, error) {
		if path == EnvFilePath(home, p.File) {
			return []byte(p.FileText), nil
		}
		return nil, errNotExist(path)
	}
}

// test:env-split-plan-is-verbatim (D-461): for an inline, a dotted and a
// section env the plan removes only the env, adds env_file, writes the file, and
// every resolved Env (and every other field) is identical afterwards; join puts
// the very same variables back.
func TestEnvSplitPlanIsVerbatim(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	inline := "env = { LOG = \"a=b, c\", URL = \"http://h:1/?x=y#z\", SP = \" x \" }  # note\n"
	dotted := "env.LOG = \"a=b, c\"\nenv.URL = \"http://h:1/?x=y#z\"\nenv.SP = \" x \"\n"
	section := "[services.api.env]\nLOG = \"a=b, c\"\nURL = \"http://h:1/?x=y#z\"\nSP = \" x \"\n\n"
	for name, env := range map[string]string{"inline": inline, "dotted": dotted, "section": section} {
		text := splitText(env)
		if name == "section" { // a table needs to follow the service's own keys
			text = strings.Replace(splitBase, "%ENV%keep = 5\n\n", "keep = 5\n\n"+env, 1)
		}
		before, err := Parse(home, text)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		p, err := PlanEnvMove(home, text, MoveSplit, "api", func(string) ([]byte, error) { return nil, errNotExist("") })
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if p.FileText != "LOG=a=b, c\nSP= x \nURL=http://h:1/?x=y#z\n" || strings.Join(p.Keys, ",") != "LOG,SP,URL" || p.File != "env/api.env" {
			t.Fatalf("%s: plan %+v", name, p)
		}
		after, err := ParseFS(home, p.Toml, overlay(home, p))
		if err != nil || !maps.Equal(after["api"].Env, before["api"].Env) || !maps.Equal(after["web"].Env, before["web"].Env) || after["api"].Keep != 5 {
			t.Fatalf("%s: after %v %v\n%s", name, after, err, p.Toml)
		}
		if strings.Contains(p.Toml, "LOG") || !strings.Contains(p.Toml, "# web comment\n[services.web]") || !strings.Contains(p.Toml, "env_file = \"env/api.env\"") {
			t.Fatalf("%s: toml:\n%s", name, p.Toml)
		}
		back, err := PlanEnvMove(home, p.Toml, MoveJoin, "api", overlay(home, p))
		if err != nil {
			t.Fatalf("%s: join: %v", name, err)
		}
		joined, err := Parse(home, back.Toml)
		if err != nil || !maps.Equal(joined["api"].Env, before["api"].Env) || strings.Contains(back.Toml, "env_file") || back.File != "env/api.env" {
			t.Fatalf("%s: joined %v %v\n%s", name, joined, err, back.Toml)
		}
	}
}

// test:env-split-plan-refuses-differences (D-461): anything that would not give
// the very same environment, or is not a plain move, is refused with nothing
// changed.
func TestEnvSplitPlanRefusesDifferences(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	gone := func(string) ([]byte, error) { return nil, errNotExist("") }
	for name, c := range map[string]struct {
		text, move, svc string
		read            func(string) ([]byte, error)
	}{
		"newline value": {splitText("env = { A = \"x\\ny\" }\n"), MoveSplit, "api", gone},
		"odd name":      {splitText("env = { \"A-B\" = \"x\" }\n"), MoveSplit, "api", gone},
		"no env":        {splitText(""), MoveSplit, "api", gone},
		"unknown":       {splitText("env = { A = \"1\" }\n"), MoveSplit, "nope", gone},
		"multiline":     {splitText("env = {\n A = \"1\" }\n"), MoveSplit, "api", gone},
		"file exists": {splitText("env = { A = \"1\" }\n"), MoveSplit, "api",
			func(string) ([]byte, error) { return []byte("A=other\n"), nil }},
		"join without file": {splitText("env = { A = \"1\" }\n"), MoveJoin, "api", gone},
		"bad move":          {splitText("env = { A = \"1\" }\n"), "sideways", "api", gone},
	} {
		if p, err := PlanEnvMove(home, c.text, c.move, c.svc, c.read); err == nil {
			t.Errorf("%s: planned %+v", name, p)
		}
	}
}

func errNotExist(string) error { return fs.ErrNotExist }
