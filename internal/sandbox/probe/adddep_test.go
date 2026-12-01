package probe

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// writeProxy writes a minimal file:// GOPROXY holding example.test/dep v1.0.0.
func writeProxy(t *testing.T, dir string) {
	t.Helper()
	v := filepath.Join(dir, "example.test/dep/@v")
	mustWrite(t, filepath.Join(v, "list"), "v1.0.0\n")
	mustWrite(t, filepath.Join(v, "v1.0.0.info"), `{"Version":"v1.0.0","Time":"2020-01-01T00:00:00Z"}`)
	mustWrite(t, filepath.Join(v, "v1.0.0.mod"), "module example.test/dep\n\ngo 1.21\n")
	f, err := os.Create(filepath.Join(v, "v1.0.0.zip"))
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for n, c := range map[string]string{
		"example.test/dep@v1.0.0/go.mod": "module example.test/dep\n\ngo 1.21\n",
		"example.test/dep@v1.0.0/dep.go": "package dep\n\nfunc One() int { return 1 }\n",
	} {
		w, _ := zw.Create(n)
		w.Write([]byte(c))
	}
	zw.Close()
	f.Close()
}

// TestAddDependencyInSrt: a session adds a module the warm cache lacks. The
// shared GOMODCACHE is read-only, so it must use a private one.
func TestAddDependencyInSrt(t *testing.T) {
	e := newAllowlistEnv(t)
	src := filepath.Join(e.root, "warmsrc")
	mustWrite(t, filepath.Join(src, "go.mod"), "module example.test/sum\n\ngo 1.21\n")
	mustWrite(t, filepath.Join(src, "sum.go"), "package sum\n")
	mustWrite(t, filepath.Join(e.session, "sub/go.mod"), "module example.test/sub\n\ngo 1.21\n")
	mustWrite(t, filepath.Join(e.session, "sub/a.go"), "package sub\n\nimport \"example.test/dep\"\n\nvar X = dep.One()\n")
	writeProxy(t, filepath.Join(e.session, "proxy"))
	master := filepath.Join(e.home, "cache/p")
	if res, err := launch.WarmCache(context.Background(), launch.Warm{Master: master, Src: src, Commit: "c1",
		Path: filepath.Join(e.goRoot, "bin") + ":/usr/bin:/bin"}); err != nil || !res.Warmed {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	// Read-only GOMODCACHE: adding a module fails (the regression D-178 names).
	if r := e.sh(`cd sub && GOPROXY="${GOPROXY%%,*},file://` + filepath.Join(e.session, "proxy") + `" GOSUMDB=off go get example.test/dep@v1.0.0`); r.code == 0 {
		t.Fatalf("go get succeeded into the read-only module cache: %+v", r)
	}
	// The documented way: a private GOMODCACHE, the shared downloads as file proxy.
	r := e.sh(`cd sub && export GOMODCACHE="$TMPDIR/m" GOSUMDB=off GOFLAGS="$GOFLAGS -mod=mod" GOPROXY="${GOPROXY%%,*},file://` + filepath.Join(e.session, "proxy") + `" && go get example.test/dep@v1.0.0 && go build ./... && echo BUILD_OK`)
	if r.code != 0 || !strings.Contains(r.stdout, "BUILD_OK") {
		t.Fatalf("adding a dependency with a private module cache = %+v", r)
	}
}
