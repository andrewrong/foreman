package live

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// test:requirement-fetch-runs-no-package-scripts-under-real-srt (D-549 ⑦): the
// download of a requirement that upgrades tool versions, run by
// launch.WarmRequirement under the real srt with the real typescript profile and
// the real pnpm (12 and 10), runs no dependency code. The fixture dependency
// (a file: tarball) has preinstall, install, postinstall and prepare scripts
// and the checkout has a .pnpmfile.cjs; each prints MARKER-RAN and writes a
// marker file (absolute path inside the package). The control installs the same
// fixture on the host with the build allowed: the markers then appear, so a
// fixture that stayed silent would be a fault of the fixture, not proof. After
// the download the offline frozen install must succeed from the requirement's
// own cache. Needs the network for the warm-up and the download.
//
// Gated like TestPnpmWarmOfflineInstallUnderRealSrt.
func TestRequirementFetchRunsNoPackageScriptsUnderRealSrt(t *testing.T) {
	srt, node := os.Getenv("FOREMAN_TEST_SRT"), os.Getenv("FOREMAN_TEST_NODE_DIR")
	if srt == "" || node == "" {
		t.Skip("FOREMAN_TEST_SRT and FOREMAN_TEST_NODE_DIR must be set")
	}
	for _, v := range []struct{ name, env string }{{"pnpm12", "FOREMAN_TEST_PNPM12_DIR"}, {"pnpm10", "FOREMAN_TEST_PNPM10_DIR"}} {
		t.Run(v.name, func(t *testing.T) {
			dir := os.Getenv(v.env)
			if dir == "" {
				t.Skip(v.env + " is not set")
			}
			requirementFetchRunsNoScripts(t, srt, node, dir)
		})
	}
}

func fixtureScripts() []string { return []string{"preinstall", "install", "postinstall", "prepare"} }

// writeFixtureProject writes a workspace (root + web) whose web depends on the
// registry package is-number and on the scripted tarball; markers go to marks.
func writeFixtureProject(t *testing.T, src, marks, pmVersion, mise string) {
	t.Helper()
	pkg := filepath.Join(filepath.Dir(src), "pkgsrc-"+filepath.Base(src), "package")
	scripts := map[string]string{}
	for _, s := range fixtureScripts() {
		scripts[s] = "node mark.js " + s
	}
	pj, _ := json.Marshal(map[string]any{"name": "marker-pkg", "version": "1.0.0", "scripts": scripts})
	files := map[string]string{
		filepath.Join(pkg, "package.json"): string(pj),
		filepath.Join(pkg, "index.js"):     "module.exports = 1\n",
		filepath.Join(pkg, "mark.js"):      "require('fs').writeFileSync(" + jsString(marks) + " + '/' + process.argv[2], 'x');console.log('MARKER-RAN ' + process.argv[2])\n",
	}
	web := map[string]string{
		"package.json":        `{"name":"ws","private":true,"packageManager":"pnpm@` + pmVersion + `"}`,
		"pnpm-workspace.yaml": "packages:\n  - web\nminimumReleaseAge: 1440\n",
		"mise.toml":           mise,
		"web/package.json":    `{"name":"web","private":true,"dependencies":{"is-number":"7.0.0","marker-pkg":"file:vendor/marker-pkg.tgz"}}`,
		"web/tsconfig.json":   "{}\n",
	}
	for n, body := range files {
		writeFile(t, n, body)
	}
	for n, body := range web {
		writeFile(t, filepath.Join(src, n), body)
	}
	if err := os.MkdirAll(filepath.Join(src, "web", "vendor"), 0o700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("tar", "-czf", filepath.Join(src, "web", "vendor", "marker-pkg.tgz"), "-C", filepath.Dir(pkg), "package").CombinedOutput(); err != nil {
		t.Fatalf("tar: %v\n%s", err, out)
	}
}

func jsString(s string) string { b, _ := json.Marshal(s); return string(b) }

func writeFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func markerFiles(marks string) []string {
	var got []string
	for _, s := range append(fixtureScripts(), "pnpmfile") {
		if _, err := os.Stat(filepath.Join(marks, s)); err == nil {
			got = append(got, s)
		}
	}
	return got
}

func requirementFetchRunsNoScripts(t *testing.T, srt, node, pnpmDir string) {
	home := liveHome(t, "fmrf")
	t.Cleanup(func() { _ = exec.Command("chmod", "-R", "u+w", home).Run() })
	path := pnpmDir + ":" + node + ":/usr/bin:/bin"
	hostEnv := []string{"PATH=" + path, "HOME=" + filepath.Join(home, "seedhome")}
	vc := exec.Command(filepath.Join(pnpmDir, "pnpm"), "--version")
	vc.Dir, vc.Env = home, hostEnv
	vb, err := vc.Output()
	if err != nil {
		t.Fatalf("pnpm --version: %v", err)
	}
	version := strings.TrimSpace(string(vb))
	master, run, db := filepath.Join(home, "cache"), filepath.Join(home, "run"), filepath.Join(home, "db")
	for _, d := range []string{master, run, db} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	profiles, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	l, err := launch.Launcher{SrtPath: srt, NodeDir: node}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	git := policy.SessionGit{Name: "foreman-session", Email: "foreman-session@users.noreply.example", DefaultBranch: "main"}
	sb := &launch.LangSandbox{Launcher: l, Inputs: policy.Inputs{Path: path, ReadPaths: []string{pnpmDir, node}, Families: policy.AllFamilies(),
		DenyWrite: []string{db}, SessionGit: git}}
	lockfileOnly := func(dir string) {
		c := exec.Command(filepath.Join(pnpmDir, "pnpm"), "install", "--lockfile-only")
		c.Dir, c.Env = dir, hostEnv
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("pnpm install --lockfile-only: %v\n%s", err, out)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute) // hang-guard
	defer cancel()

	// The master is warmed for the old tools (a project without the fixture).
	warmSrc := filepath.Join(home, "warmsrc")
	writeFile(t, filepath.Join(warmSrc, "package.json"), `{"name":"ws","private":true,"packageManager":"pnpm@`+version+`"}`)
	writeFile(t, filepath.Join(warmSrc, "pnpm-workspace.yaml"), "packages:\n  - web\n")
	writeFile(t, filepath.Join(warmSrc, "mise.toml"), "[tools]\nnode = \"22\"\n")
	writeFile(t, filepath.Join(warmSrc, "web", "package.json"), `{"name":"web","private":true,"dependencies":{"is-number":"7.0.0"}}`)
	writeFile(t, filepath.Join(warmSrc, "web", "tsconfig.json"), "{}\n")
	lockfileOnly(warmSrc)
	res, err := launch.WarmCache(ctx, launch.Warm{Master: master, Src: warmSrc, Commit: "c1", Path: path, Sandbox: sb, Langs: stagecheck.LangWarms(profiles, warmSrc)})
	if err != nil || !res.Warmed || len(res.LangFailed) != 0 {
		t.Fatalf("warm = %+v, %v\n%s", res, err, res.Log)
	}

	// Control: the same fixture, built on the host with the build allowed.
	ctlMarks := filepath.Join(home, "ctl-marks")
	ctl := filepath.Join(home, "ctl")
	if err := os.MkdirAll(ctlMarks, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFixtureProject(t, ctl, ctlMarks, version, "[tools]\nnode = \"24\"\n")
	writeFile(t, filepath.Join(ctl, "pnpm-workspace.yaml"), "packages:\n  - web\ndangerouslyAllowAllBuilds: true\n")
	lockfileOnly(ctl)
	c := exec.Command(filepath.Join(pnpmDir, "pnpm"), "install", "--frozen-lockfile")
	c.Dir, c.Env = ctl, hostEnv
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("control install: %v\n%s", err, out)
	}
	if got := markerFiles(ctlMarks); !strings.Contains(strings.Join(got, ","), "postinstall") {
		t.Fatalf("control: the fixture left markers %v, want postinstall among them (the fixture proves nothing)", got)
	}

	// The requirement: new tool versions, the fixture dependency, a lockfile.
	marks := filepath.Join(home, "marks")
	if err := os.MkdirAll(marks, 0o700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(home, "req")
	writeFixtureProject(t, src, marks, version, "[tools]\nnode = \"24\"\n")
	lockfileOnly(src)
	writeFile(t, filepath.Join(src, ".pnpmfile.cjs"), "require('fs').writeFileSync("+jsString(filepath.Join(marks, "pnpmfile"))+",'x');console.log('MARKER-RAN pnpmfile');module.exports={hooks:{}}\n")
	langs := stagecheck.LangWarms(profiles, src)
	if len(langs) != 1 || len(langs[0].Fetch) == 0 {
		t.Fatalf("language warm-ups %+v", langs)
	}
	rr, err := launch.WarmRequirement(ctx, launch.ReqWarm{Master: master, Key: "task/x", Src: src, Langs: langs, Sandbox: sb})
	if err != nil || !rr.Fetched || rr.Dir == "" {
		t.Fatalf("requirement download = %+v, %v\n%s", rr, err, rr.Log)
	}
	if got := markerFiles(marks); len(got) != 0 || strings.Contains(rr.Log, "MARKER-RAN") {
		t.Fatalf("the download ran dependency code: markers %v\n%s", got, rr.Log)
	}

	// The check's own prepare, offline, from the requirement's own cache.
	pol, err := policy.New(policy.Inputs{SessionRepo: src, RunTmp: run, ProjectCacheDir: master, DenyWrite: []string{master, db}, Path: path,
		ReadPaths: []string{pnpmDir, node}, LangCaches: model.LangCaches(profiles), SessionGit: git})
	if err != nil {
		t.Fatal(err)
	}
	pol = pol.WithReqCache(rr.Dir)
	_ = os.Remove(filepath.Join(src, ".pnpmfile.cjs")) // its lockfile checksum is not the point here
	var out bytes.Buffer
	for _, d := range []string{".", "web"} {
		if _, err := os.Stat(filepath.Join(src, d, "node_modules")); err == nil {
			t.Logf("the download left %s/node_modules in the checkout", d)
		}
	}
	ex, err := l.Run(ctx, pol, []string{"pnpm", "install", "--frozen-lockfile", "--offline", "--ignore-scripts"}, launch.IO{Stdout: &out, Stderr: &out, Dir: "web"})
	if err != nil || ex.Code != 0 {
		t.Fatalf("offline prepare = %+v, %v\n%s\ndownload log:\n%s", ex, err, out.String(), rr.Log)
	}
	if _, err := os.Stat(filepath.Join(src, "web", "node_modules", "is-number", "index.js")); err != nil {
		t.Errorf("registry dependency not installed: %v\n%s", err, out.String())
	}
	if got := markerFiles(marks); len(got) != 0 {
		t.Errorf("the offline install ran dependency code: %v", got)
	}
}
