package privguard

import (
	"bytes"
	"strings"
	"testing"
)

// The D-589 relaxations: values that name no private host, files that carry no
// private data, and obvious fakes stop failing; real-looking values still do.
// Every private-looking input is assembled at run time (C-09).

func assertClean(t *testing.T, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if got := Scan("x.md", []byte(l)); len(got) != 0 {
			t.Errorf("%q: unexpected findings %v", l, kinds(got))
		}
	}
}

func assertHit(t *testing.T, kind string, lines ...string) {
	t.Helper()
	for _, l := range lines {
		if got := Scan("x.md", []byte(l)); !has(got, kind) {
			t.Errorf("%q: want %s, got %v", l, kind, kinds(got))
		}
	}
}

func TestPrivguardReservedHostsAreNotHits(t *testing.T) {
	assertClean(t,
		"curl localhost:8080/health",
		"open http://app.localhost:3000/",
		"dial 0.0.0.0:8000",
		"db at host.docker.internal:5432",
		"call api.example.com:443",
		"call EXAMPLE.org:80 and www.example.net:8443",
		"svc.example:5432",
		"mock svc.test:8080 and bad.invalid:80",
		"doc ranges 192.0.2.1:80 198.51.100.7 203.0.113.250:9000",
		"loopback 127.1.2.3:80",
	)
	// RFC 1918 and CGNAT are where the owner's LAN and tailnet live: still hits.
	assertHit(t, "ipv4",
		"dial "+ip(),
		"dial "+j("192.", "168.", "1.", "5")+":80",
		"dial "+j("172.", "16.", "0.", "9"),
		"tailnet "+j("100.", "64.", "1.", "2")+":22",
		"tailnet "+j("100.", "127.", "255.", "1"),
	)
	assertHit(t, "host-port",
		"dial "+j("db.corp.", "io:5432"),
		"dial "+j("example.com.", "evil.io", ":80"), // a reserved name only as a suffix label chain
		"dial "+j("notlocalhost.", "dev:80"),
	)
}

func TestPrivguardEnvTemplatesAllowedOthersForbidden(t *testing.T) {
	for _, name := range []string{".env.example", ".env.sample", ".env.template", "svc/.env.example", "app.env.example", "web.env.sample"} {
		if fs := Scan(name, []byte("API_URL=http://localhost:3000\nTOKEN=changeme\n")); len(fs) != 0 {
			t.Errorf("%s: template must be allowed, got %v", name, fs)
		}
	}
	// A template's content is still scanned.
	fs := Scan(".env.example", []byte("TOKEN="+ghToken()+"\nHOME="+homePath()+"\n"))
	if !has(fs, "github-pat") || !has(fs, "abs-path") {
		t.Errorf("template content not scanned: %v", kinds(fs))
	}
	for _, name := range []string{".env", ".env.local", ".env.production", "x/.env.example.bak", ".env.examples"} {
		if fs := Scan(name, []byte("A=1")); !has(fs, "forbidden-file") {
			t.Errorf("%s: want forbidden-file, got %v", name, kinds(fs))
		}
	}
}

func TestPrivguardSmallAssetsAllowed(t *testing.T) {
	bin := func(n int) []byte { return append([]byte("\x89PNG\x00"), bytes.Repeat([]byte{0x01}, n-5)...) }
	allowed := []struct {
		name string
		size int
	}{
		{"logo.png", 1024}, {"a/b/photo.JPG", 2048}, {"x.jpeg", 100}, {"x.gif", 100}, {"x.webp", 100}, {"favicon.ico", 100},
		{"icon.png", MaxImageBytes},
		{"click.mp3", MaxMediaBytes}, {"a.wav", 5000}, {"a.ogg", 5000}, {"a.m4a", 5000}, {"a.flac", 5000},
		{"f.woff", 5000}, {"f.woff2", MaxMediaBytes}, {"f.ttf", 5000}, {"f.otf", 5000},
	}
	for _, c := range allowed {
		if fs := Scan(c.name, bin(c.size)); len(fs) != 0 {
			t.Errorf("%s (%d bytes): want allowed, got %v", c.name, c.size, fs)
		}
	}
	// An asset is not read as text: its bytes can look like anything.
	if fs := Scan("meta.png", append(bin(100), []byte(" "+homePath())...)); len(fs) != 0 {
		t.Errorf("asset scanned as text: %v", fs)
	}
	// A text svg is an image under the image cap and its markup is scanned.
	if fs := Scan("logo.svg", []byte("<svg xmlns=\"x\"></svg>\n")); len(fs) != 0 {
		t.Errorf("small svg: %v", fs)
	}
	if fs := Scan("logo.svg", []byte("<!-- "+homePath()+" -->")); !has(fs, "abs-path") {
		t.Errorf("svg content not scanned: %v", kinds(fs))
	}

	refused := []struct {
		name    string
		content []byte
	}{
		{"big.png", bin(MaxImageBytes + 1)}, {"big.jpg", bin(MaxImageBytes + 1)}, {"big.svg", bytes.Repeat([]byte("a"), MaxImageBytes+1)},
		{"big.mp3", bin(MaxMediaBytes + 1)}, {"big.woff2", bin(MaxMediaBytes + 1)},
		{"screenshot.png", bin(100)}, {"docs/Screenshot 2026.png", bin(100)}, {"my-screen-shot.jpg", bin(100)},
		{"shots/截图.png", bin(100)}, {"screenshot.svg", []byte("<svg/>")},
	}
	for _, c := range refused {
		if fs := Scan(c.name, c.content); !has(fs, "forbidden-file") {
			t.Errorf("%s: want forbidden-file, got %v", c.name, kinds(fs))
		}
	}
	// A native binary does not become an asset by its name.
	if fs := Scan("fake.png", []byte("\x7fELF\x02\x01\x01")); !has(fs, "binary") {
		t.Errorf("ELF named .png: %v", kinds(fs))
	}
	// Archives, keys and databases stay forbidden.
	for _, name := range []string{"a.zip", "a.pem", "a.db", "a.bmp", "a.heic"} {
		if fs := Scan(name, bin(10)); !has(fs, "forbidden-file") {
			t.Errorf("%s: want forbidden-file, got %v", name, kinds(fs))
		}
	}
}

func TestPrivguardUrlCredentialsOfFakeHostsAreNotHits(t *testing.T) {
	pw := j("s3cr3t", "value")
	clean := []string{
		"postgres://app:" + pw + "@localhost:5432/db",
		"postgres://app:" + pw + "@127.0.0.1/db",
		"redis://app:" + pw + "@0.0.0.0:6379",
		"http://app:" + pw + "@[::1]:8080/x",
		"http://app:" + pw + "@db.example.com/x",
		"http://app:" + pw + "@svc.test/x",
		"http://app:" + pw + "@host.docker.internal/x",
		"http://app:" + pw + "@db:5432/x", // a single-label name (compose service)
		"http://app:" + pw + "@192.0.2.5/x",
	}
	assertClean(t, clean...)
	cred := func(host string) string { return j("https", "://bot:", pw, "@", host) }
	assertHit(t, "url-credentials",
		cred(j("host.corp.", "io/x")),
		cred(ip()+"/x"),
		cred(j("100.", "64.", "1.", "2")+":8080"),
		cred(j("localhost.", "corp.io")+"/x"),
	)
}

func TestPrivguardGitleaksAllowMarker(t *testing.T) {
	assertClean(t,
		"token = \""+ghToken()+"\" // gitleaks:allow",
		"key: "+ghToken()+" # gitleaks:allow",
		pem()+" # gitleaks:allow",
		"https://bot:"+j("s3cr3t", "value")+"@"+j("host.corp.", "io/x")+" gitleaks:allow",
	)
	// The marker covers its own line only.
	fs := Scan("x.md", []byte("# gitleaks:allow\nkey: "+ghToken()+"\n"))
	if len(fs) != 1 || fs[0].Line != 2 || fs[0].Kind != "github-pat" {
		t.Errorf("marker on another line must not exempt: %v", fs)
	}
	// It exempts P1 only: local identity on the same line still hits.
	assertHit(t, "abs-path", homePath()+" gitleaks:allow")
	// Foreman's own secret values always block.
	sc, err := New(Config{OwnSecrets: []string{"own-secret-value-123"}})
	if err != nil {
		t.Fatal(err)
	}
	if fs := sc.Scan("x.md", []byte("v=own-secret-value-123 gitleaks:allow")); !has(fs, ownKind) {
		t.Errorf("own secret exempted by gitleaks:allow: %v", fs)
	}
	// privguard:allow still never exempts a secret.
	sc, _ = New(Config{AllowReasons: []string{"rule-definition"}})
	if fs := sc.Scan("x.md", []byte(ghToken()+" privguard:allow rule-definition")); !has(fs, "github-pat") {
		t.Errorf("privguard:allow exempted a secret: %v", fs)
	}
}

func TestPrivguardPemWithoutKeyMaterialIsNotAHit(t *testing.T) {
	begin := j("-----BEG", "IN PRIV", "ATE KEY-----")
	end := j("-----E", "ND PRIV", "ATE KEY-----")
	body := strings.Repeat("MIIEvQIBADANBgkqhkiG9w0BAQEFAASC", 3)
	assertClean(t,
		`["`+begin+`\nsecret\n`+end+`", "[REDACTED]"]`,
		begin+" fake "+end,
		begin+end,
		"x = '"+begin+"\\nnot-a-key\\n"+end+"'",
	)
	assertHit(t, "private-key",
		begin,      // header alone: the body is on the next lines
		begin+`",`, // a quoted header of a multi-line block
		`"`+begin+`\n`+body+`\n`+end+`"`, // an escaped one-line block holding key material
		begin+" "+body+" "+end,
	)
}

func TestPrivguardRelaxedRulesThroughPushGate(t *testing.T) {
	r := newGateRepo(t, map[string]string{"a.txt": "keep\n"})
	r.commit("fixtures", noreplyAddr, map[string]string{
		"web/.env.example":   "API=http://localhost:3000\nDB=postgres://app:" + j("pw", "pw") + "@db:5432/x\n",
		"web/logo.png":       "\x89PNG\x00\x01\x02",
		"web/click.mp3":      "ID3\x00\x01",
		"web/font.woff2":     "wOF2\x00\x01",
		"docs/run.md":        "call api.example.com:443 and 0.0.0.0:80 and host.docker.internal:5432\n",
		"src/redact_test.go": "x := \"" + j("-----BEG", "IN PRIV", "ATE KEY-----") + "\\nsecret\\n" + j("-----E", "ND PRIV", "ATE KEY-----") + "\"\n",
		"src/token.go":       "var t = \"" + ghToken() + "\" // gitleaks:allow\n",
	})
	if err := r.check(""); err != nil {
		t.Fatalf("relaxed inputs must pass the per-PR gate: %v", err)
	}
	r.commit("still bad", noreplyAddr, map[string]string{
		"web/.env":           "A=1\n",
		"web/screenshot.png": "\x89PNG\x00\x01",
		"web/big.png":        "\x89PNG\x00" + strings.Repeat("x", MaxImageBytes),
		"docs/lan.md":        "host " + ip() + " and " + j("100.", "64.", "1.", "2") + "\n",
	})
	got := describe(refusal(t, r.check("")))
	for _, want := range []string{"web/.env@", "web/screenshot.png@", "web/big.png@", "docs/lan.md@"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, bad := range []string{"web/logo.png", "click.mp3", "font.woff2", ".env.example", "docs/run.md", "redact_test.go", "token.go"} {
		if strings.Contains(got, bad) {
			t.Errorf("must not flag %s:\n%s", bad, got)
		}
	}
}
