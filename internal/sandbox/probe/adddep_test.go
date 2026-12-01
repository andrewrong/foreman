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

// TestAddDependencyInSrt: D-178 ④. While the checkout has the dependency
// inputs the warm cache was built from, the module cache is read-only. Once the
// session has changed go.mod, the next Run of the same directory gets a private
// writable module cache by itself: go build downloads the module, with no
// GOMODCACHE or other cache override (only the offline source of the module,
// a file proxy, is added).
func TestAddDependencyInSrt(t *testing.T) {
	e := newAllowlistEnv(t)
	const rootMod = "module example.invalid/hello\n\ngo 1.21\n" // the session checkout's go.mod
	src := filepath.Join(e.root, "warmsrc")
	mustWrite(t, filepath.Join(src, "go.mod"), rootMod)
	mustWrite(t, filepath.Join(src, "main.go"), "package main\n\nfunc main() {}\n")
	writeProxy(t, filepath.Join(e.session, "proxy"))
	master := filepath.Join(e.home, "cache/p")
	if res, err := launch.WarmCache(context.Background(), launch.Warm{Master: master, Src: src, Commit: "c1",
		Path: filepath.Join(e.goRoot, "bin") + ":/usr/bin:/bin"}); err != nil || !res.Warmed {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	proxy := `GOSUMDB=off GOPROXY="${GOPROXY%%,*},file://` + filepath.Join(e.session, "proxy") + `"`
	// Same inputs as the warm-up: shared and read-only, adding a module fails.
	if r := e.sh(`export ` + proxy + ` && go get example.test/dep@v1.0.0`); r.code == 0 {
		t.Fatalf("go get succeeded into the read-only module cache: %+v", r)
	}
	// The session now declares the dependency (it cannot download it itself).
	mustWrite(t, filepath.Join(e.session, "go.mod"), rootMod+"\nrequire example.test/dep v1.0.0\n")
	mustWrite(t, filepath.Join(e.session, "dep.go"), "package main\n\nimport \"example.test/dep\"\n\nvar X = dep.One()\n")
	r := e.sh(`export GOFLAGS="$GOFLAGS -mod=mod" ` + proxy + ` && go build ./... && echo BUILD_OK`)
	if r.code != 0 || !strings.Contains(r.stdout, "BUILD_OK") {
		t.Fatalf("building after a dependency change (private module cache expected) = %+v", r)
	}
}
