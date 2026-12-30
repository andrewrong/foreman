// Package policy builds the OS-level sandbox policy for one session run
// (spec/design/access.yaml R0..R3, C-08, D-066) and renders it as srt
// settings JSON. It reads nothing from the process environment.
package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

// Family is a package-repository host family granted by access.yaml R0.
type Family string

// Host families of R0.
const (
	FamilyGo     Family = "go"
	FamilyNPM    Family = "npm"
	FamilyPython Family = "python"
	FamilyRust   Family = "rust"
	FamilyGitHub Family = "github-download"
)

func familyHosts() map[Family][]string {
	return map[Family][]string{
		FamilyGo:     {"proxy.golang.org", "sum.golang.org", "*.googleapis.com"},
		FamilyNPM:    {"registry.npmjs.org", "*.npmjs.org"},
		FamilyPython: {"pypi.org", "files.pythonhosted.org"},
		FamilyRust:   {"crates.io", "static.crates.io", "index.crates.io"},
		FamilyGitHub: {"objects.githubusercontent.com", "codeload.github.com"},
	}
}

// AllFamilies lists every R0 family in a fixed order.
func AllFamilies() []Family {
	return []Family{FamilyGo, FamilyNPM, FamilyPython, FamilyRust, FamilyGitHub}
}

// Hosts returns the hosts of a family, or nil for an unknown family.
func (f Family) Hosts() []string { return append([]string(nil), familyHosts()[f]...) }

// Cred is one environment credential passed in by the caller. Only the two
// C-08 classes exist: the model token and R1 test credentials.
type Cred struct{ Name, Value string }

// ModelToken is the harness credential (foreman-specific, revocable, D-045).
type ModelToken Cred

// TestCred is an R1 development test credential (no production authority).
type TestCred Cred

// Inputs describe one run. All paths must be clean and absolute.
type Inputs struct {
	SessionRepo string // writable: the session's own repo (D-045)
	RunTmp      string // writable: run temp dir; HOME lives inside
	// ShortTmp is the session's TMPDIR (D-102): a short directory the caller
	// created under the system temp root, writable and readable for this Run
	// only, so project tests can bind unix sockets below it. Empty means
	// TMPDIR is RunTmp.
	ShortTmp string
	// CacheRoot is writable and readable and holds GOCACHE, GOMODCACHE and the
	// language caches; empty means RunTmp. Only the cache warm-up sets it, to the
	// staging directory it builds the master in (D-135): RunTmp must stay short
	// (unix socket), the staging directory is not.
	CacheRoot string
	// GoCacheInTmp puts the private GOCACHE overlay inside ShortTmp (D-543), so
	// a tmp root on a RAM disk takes the throwaway cache writes and the overlay
	// goes with the short TMPDIR. Ignored when CacheRoot is set or ShortTmp is
	// empty.
	GoCacheInTmp bool
	// CacheDirs names the directory of single language caches (name -> dir),
	// each readable and writable, with CacheRoot empty: the language warm-ups
	// (D-178 ⑧) write their package manager's store and nothing else of the
	// warm version, not the Go caches or the version's own record files.
	CacheDirs   map[string]string
	ForemanHome string // denyWrite: foremand's home (mirror, db, caches); empty when DenyWrite lists subdirectories instead
	// DenyWrite lists denyWrite subdirectories of FOREMAN_HOME (access.yaml
	// layout: db/, config/, projects/<p>/repo.git/, projects/<p>/integrate/).
	// The whole home cannot be denied because session repos and run dirs
	// live inside it, so a deployment sets this and leaves ForemanHome empty.
	DenyWrite []string
	// ProjectCacheDir is the per-project Go cache master (D-066); never
	// writable from the session. The session works on a clone in RunTmp.
	ProjectCacheDir string
	OwnerHome       string   // owner home: denyRead as a whole, ~/.ssh ... listed too
	DenyRead        []string // secrets dirs and other denied paths (must exist)

	// Read allowlist (D-080, D-081). Everything under a deny root is
	// unreadable except the allowRead paths: SessionRepo, RunTmp, MirrorRepo,
	// HarnessPaths and ReadPaths. Nothing is inferred; the owner configures
	// ReadPaths and DenyRoots (sandbox.read_paths, sandbox.deny_roots).
	DenyRoots []string
	// MirrorRepo is the project's mirror repo.git. Only its objects/ is
	// allowRead (session repos borrow its objects, access.yaml R0); config and
	// refs stay unreadable. Its write protection comes from
	// the caller listing it in DenyWrite.
	MirrorRepo string
	// HarnessPaths are the install paths the harness adapter declares
	// (api.Invocation.ReadPaths).
	HarnessPaths []string
	ReadPaths    []string // toolchain directories, from sandbox.read_paths
	// HeadlessShell is the browser the session renders pages with
	// (sandbox.headless_shell, D-524); its directory becomes readable. "" is off.
	HeadlessShell string

	// SessionGit fills the generated session .gitconfig (D-082).
	SessionGit SessionGit

	systemRoots   []string // resolved by New: SystemDenyRoots (D-090 ⑥)
	ownerSecrets  []string // resolved by New: OwnerHome/<secret dirs>
	mirrorObjects string   // resolved by New: MirrorRepo/objects (access.yaml R0)
	toolDirs      []string // WithToolchain: the project's mise dirs, first on PATH (D-085)
	warm          Warm     // set per Run by WithWarm (D-178)
	reqCache      string   // set per Run by WithReqCache (D-549)

	Families   []Family // R0 package hosts
	ModelHost  string   // declared by the harness adapter
	ExtraHosts []string // R1 declared external hosts
	LocalBind  bool     // per-role localhost binding (default false)
	// SysvIPC is access.sysv_ipc (D-313): the run needs System V shared
	// memory and semaphores (an embedded Postgres). It cannot be expressed in
	// the srt settings; the launcher picks the SysV-IPC srt build for it.
	SysvIPC bool

	// Environment values, supplied by the caller (never read from os).
	Path string // PATH for the session: the base, after the toolchain dirs and NodeDir
	// nodeDir is the real node directory (sandbox.node_dir, D-532): a project
	// without a node pin finds its node. It sits after the toolchain dirs of
	// WithToolchain and before Path, so a mise.toml pin wins and a system or
	// shim node never does. The launcher sets it (WithNodeDir).
	nodeDir string
	Lang    string // default en_US.UTF-8
	GoFlags string // optional
	// GoMaxProcs, if positive, is the ceiling of GOMAXPROCS for every process of
	// the run, including the go command's parallel builds (l0_budget.gomaxprocs, CF-12).
	GoMaxProcs int
	// Machine (ncpu, load1 at each Env) makes the share clamp(floor(ncpu-load1), 1, GoMaxProcs), D-614.
	Machine func() (ncpu int, load1 float64)
	// LangCaches maps an environment variable of a language profile's cache
	// (npm_config_cache, UV_CACHE_DIR ...) to the name of its directory in the
	// project cache master; the run gets a clone at RunTmp/<name> (D-135).
	LangCaches map[string]string
	// ToolEnv are toolchain variables for the command environment (RUSTUP_HOME);
	// see WithToolchainEnv.
	ToolEnv map[string]string
	// SDKRoot is SDKROOT for the command environment (D-366); empty means
	// DarwinSDKRoot at New.
	SDKRoot string
	// Mise is the owner's mise data directory, so `mise exec` in the sandbox
	// finds the tools already installed (D-381); zero means none.
	Mise      MiseDirs
	Model     *ModelToken
	TestCreds []TestCred
}

// Policy is a validated policy.
type Policy struct{ in Inputs }

// ownerSecretDirs are denied relative to OwnerHome.
func ownerSecretDirs() []string {
	return []string{".ssh", ".config/gh", ".aws", ".gnupg", ".netrc", ".docker", ".kube", ".npmrc", ".pypirc", ".git-credentials", ".cargo/credentials.toml", ".cargo/credentials"}
}

const maxRunTmpLen = 70

// MaxShortTmpLen is the longest ShortTmp: a project test appends its own
// TestName<rand>/001/ and a socket name to it and must stay under the 104-byte
// sun_path of macOS (D-102).
const MaxShortTmpLen = shorttmp.MaxLen

// New validates inputs and returns a Policy.
func New(in Inputs) (Policy, error) {
	denied, err := checkPaths(in)
	if err != nil {
		return Policy{}, err
	}
	in, err = resolveInputs(in)
	if err != nil {
		return Policy{}, err
	}
	denied = append([]string{}, in.DenyWrite...)
	if in.ForemanHome != "" {
		denied = append(denied, in.ForemanHome)
	}
	if err := checkSessionDirs(in, denied); err != nil {
		return Policy{}, err
	}
	if err := checkAllowRead(in); err != nil {
		return Policy{}, err
	}
	if err := checkMise(in); err != nil {
		return Policy{}, err
	}
	if err := checkSessionGit(in.SessionGit); err != nil {
		return Policy{}, err
	}
	// srt creates a unix socket "<RunTmp>/srt-mux-<pid>-<n>.sock"; sun_path
	// holds ~104 bytes on macOS, so a long RunTmp breaks every launch.
	if len(in.RunTmp) > maxRunTmpLen {
		return Policy{}, fmt.Errorf("policy: RunTmp longer than %d bytes (unix socket path limit)", maxRunTmpLen)
	}
	if len(in.ShortTmp) > MaxShortTmpLen {
		return Policy{}, fmt.Errorf("policy: ShortTmp longer than %d bytes (unix socket path limit)", MaxShortTmpLen)
	}
	if in.Path == "" {
		return Policy{}, errors.New("policy: Path is required")
	}
	if in.SDKRoot == "" {
		in.SDKRoot = DarwinSDKRoot()
	}
	if in.SDKRoot != "" {
		if err := absPath("SDKRoot", in.SDKRoot); err != nil {
			return Policy{}, err
		}
	}
	for _, h := range hostList(in) {
		if err := validHost(h); err != nil {
			return Policy{}, err
		}
	}
	for _, f := range in.Families {
		if familyHosts()[f] == nil {
			return Policy{}, fmt.Errorf("policy: unknown host family %q", f)
		}
	}
	if err := checkCreds(in); err != nil {
		return Policy{}, err
	}
	return Policy{in: in}, nil
}

// checkPaths validates every path input and returns the deny-write list.
func checkPaths(in Inputs) ([]string, error) {
	for name, p := range map[string]string{"SessionRepo": in.SessionRepo, "RunTmp": in.RunTmp} {
		if err := absPath(name, p); err != nil {
			return nil, err
		}
	}
	if in.ForemanHome == "" && len(in.DenyWrite) == 0 {
		return nil, errors.New("policy: ForemanHome or DenyWrite is required")
	}
	denied := append([]string{}, in.DenyWrite...)
	if in.ForemanHome != "" {
		denied = append(denied, in.ForemanHome)
	}
	for _, p := range denied {
		if err := absPath("DenyWrite", p); err != nil {
			return nil, err
		}
	}
	for name, p := range map[string]string{"Mise.Data": in.Mise.Data, "ProjectCacheDir": in.ProjectCacheDir, "OwnerHome": in.OwnerHome, "MirrorRepo": in.MirrorRepo, "ShortTmp": in.ShortTmp, "CacheRoot": in.CacheRoot} {
		if p != "" {
			if err := absPath(name, p); err != nil {
				return nil, err
			}
		}
	}
	for name, p := range in.CacheDirs {
		if err := absPath("CacheDirs "+name, p); err != nil {
			return nil, err
		}
	}
	for name, list := range map[string][]string{"DenyRead": in.DenyRead, "DenyRoots": in.DenyRoots,
		"HarnessPaths": in.HarnessPaths, "ReadPaths": in.ReadPaths, "HeadlessShell": nonEmpty(in.HeadlessShell)} {
		for _, p := range list {
			if err := absPath(name, p); err != nil {
				return nil, err
			}
		}
	}
	return denied, nil
}

// checkSessionDirs: a deny-write ancestor would silently override the
// allowWrite entry.
func checkSessionDirs(in Inputs, denied []string) error {
	for name, p := range map[string]string{"SessionRepo": in.SessionRepo, "RunTmp": in.RunTmp, "ShortTmp": in.ShortTmp} {
		if p == "" {
			continue
		}
		if in.ProjectCacheDir != "" && within(p, in.ProjectCacheDir) {
			return fmt.Errorf("policy: %s is inside a deny-write directory", name)
		}
		for _, d := range denied {
			if within(p, d) {
				return fmt.Errorf("policy: %s is inside a deny-write directory", name)
			}
		}
	}
	return nil
}

func absPath(name, p string) error {
	if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return fmt.Errorf("policy: %s must be a clean absolute path", name)
	}
	return nil
}

func within(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/")
}

func validHost(h string) error {
	if h == "" || strings.ContainsAny(h, "/: \t\n\"") || strings.Contains(h, "**") {
		return fmt.Errorf("policy: invalid host %q", h)
	}
	return nil
}

func hostList(in Inputs) []string {
	set := map[string]bool{}
	for _, f := range in.Families {
		for _, h := range familyHosts()[f] {
			set[h] = true
		}
	}
	if in.ModelHost != "" {
		set[in.ModelHost] = true
	}
	for _, h := range in.ExtraHosts {
		set[h] = true
	}
	return sortedKeys(set)
}

// AllowedHosts returns the sorted, de-duplicated allowed host list.
func (p Policy) AllowedHosts() []string { return hostList(p.in) }

// SessionRepo returns the writable session repo.
func (p Policy) SessionRepo() string { return p.in.SessionRepo }

// RunTmp returns the run temp dir.
func (p Policy) RunTmp() string { return p.in.RunTmp }

// Tmp returns the session's TMPDIR: ShortTmp when set (D-102), else RunTmp.
func (p Policy) Tmp() string {
	if p.in.ShortTmp != "" {
		return p.in.ShortTmp
	}
	return p.in.RunTmp
}

// LocalBind reports whether localhost binding is allowed.
func (p Policy) LocalBind() bool { return p.in.LocalBind }

// SysvIPC reports whether the run may use System V shared memory and
// semaphores (D-313).
func (p Policy) SysvIPC() bool { return p.in.SysvIPC }

// DenyReadPaths returns the sorted denyRead list.
func (p Policy) DenyReadPaths() []string {
	set := map[string]bool{}
	for _, d := range p.in.DenyRead {
		set[d] = true
	}
	for _, d := range p.in.DenyRoots {
		set[d] = true
	}
	for _, d := range p.in.systemRoots {
		set[d] = true
	}
	if p.in.OwnerHome != "" {
		set[p.in.OwnerHome] = true
		for _, d := range p.in.ownerSecrets {
			set[d] = true
		}
	}
	return sortedKeys(set)
}

// AllowReadPaths returns the sorted allowRead list (D-080, D-081).
func (p Policy) AllowReadPaths() []string {
	set := map[string]bool{p.in.SessionRepo: true, p.in.RunTmp: true}
	if p.in.CacheRoot != "" {
		set[p.in.CacheRoot] = true
	}
	for _, d := range p.in.CacheDirs {
		set[d] = true
	}
	if p.in.ShortTmp != "" {
		set[p.in.ShortTmp] = true
	}
	if p.in.mirrorObjects != "" {
		set[p.in.mirrorObjects] = true
	}
	if p.in.warm.Dir != "" {
		set[p.in.warm.Dir] = true
	}
	if p.in.warm.ProgExe != "" {
		set[p.in.warm.ProgExe] = true
	}
	for _, d := range p.in.warm.ReadDirs {
		set[d] = true
	}
	shellDir := ""
	if p.in.HeadlessShell != "" {
		shellDir = filepath.Dir(p.in.HeadlessShell)
	}
	for _, l := range [][]string{p.in.HarnessPaths, p.in.ReadPaths, p.in.pathReads(), {p.in.Mise.Data, shellDir}} {
		for _, d := range l {
			if d != "" {
				set[d] = true
			}
		}
	}
	return sortedKeys(set)
}

// pathReads returns the PATH directories that lie under the owner home or a
// deny root (D-380). A program on PATH has to be resolvable and runnable, so
// the directory is readable (read-only); `mise` in ~/.local/bin is the case.
// PATH entries elsewhere are not under a denied tree and need nothing, and one
// inside a named secret directory is never allowed.
func (in Inputs) pathReads() []string {
	if in.fullPath() == "" {
		return nil
	}
	roots := append([]string{}, in.DenyRoots...)
	if in.OwnerHome != "" {
		roots = append(roots, in.OwnerHome)
	}
	secrets := append(append([]string{}, in.DenyRead...), in.ownerSecrets...)
	var out []string
	for _, d := range strings.Split(in.fullPath(), ":") {
		if !underAny(roots, d) || underAny(secrets, d) {
			continue
		}
		out = append(out, d)
	}
	return out
}

func underAny(roots []string, p string) bool {
	for _, r := range roots {
		if r != "" && within(p, r) {
			return true
		}
	}
	return false
}

// DenyWritePaths returns the sorted denyWrite list.
func (p Policy) DenyWritePaths() []string {
	set := map[string]bool{}
	if p.in.ForemanHome != "" {
		set[p.in.ForemanHome] = true
	}
	for _, d := range p.in.DenyWrite {
		set[d] = true
	}
	if p.in.ProjectCacheDir != "" {
		set[p.in.ProjectCacheDir] = true
	}
	return sortedKeys(set)
}

// Home is the HOME of the session, inside the run tmp.
func (p Policy) Home() string { return filepath.Join(p.in.RunTmp, "home") }

// ProjectCacheDir is the project cache master (never writable from the
// session); empty when the policy has none.
func (p Policy) ProjectCacheDir() string { return p.in.ProjectCacheDir }

// DefaultGoFlags are the GOFLAGS of sessions, L0 and the cache warm-up (they
// must agree, or the build cache would not hit). -trimpath keeps package
// action IDs independent of the per-run module cache path; without it every
// dependency in GOMODCACHE would recompile in each run. -modcacherw keeps the
// module cache deletable (D-086 removes the run directory). -buildvcs=false
// stops go from querying git, whose stat cache write into the read-only module
// cache prints "operation not permitted" (D-694).
const DefaultGoFlags = "-trimpath -modcacherw -buildvcs=false"

// GoCache is the session's writable clone of the project Go build cache.
func (p Policy) GoCache() string {
	if p.in.CacheRoot == "" && p.in.GoCacheInTmp && p.in.ShortTmp != "" {
		return filepath.Join(p.in.ShortTmp, "gocache") // D-543
	}
	return filepath.Join(p.cacheBase(), "gocache")
}

// cacheBase is the directory the caches live in.
func (p Policy) cacheBase() string {
	if p.in.CacheRoot != "" {
		return p.in.CacheRoot
	}
	return p.in.RunTmp
}

// LangCache is the run's writable clone of the language cache called name.
func (p Policy) LangCache(name string) string {
	if d := p.sharedDir(name); d != "" {
		return d // D-178: read in place from the leased warm version
	}
	if d := p.in.CacheDirs[name]; d != "" {
		return d
	}
	if name == CargoTargetName && p.in.ShortTmp != "" {
		return filepath.Join(p.in.ShortTmp, name) // build output follows the short TMPDIR, as GOTMPDIR does
	}
	return filepath.Join(p.cacheBase(), name)
}

// CargoTargetName is the cache name of CARGO_TARGET_DIR (profiles/rust): with a
// short TMPDIR the directory lives inside it, so tmp_root decides where cargo
// writes its build output.
const CargoTargetName = shorttmp.CargoTargetDir

// LangCaches returns the variable to cache name mapping of Inputs.
func (p Policy) LangCaches() map[string]string { return p.in.LangCaches }

// GoModCache is the session's writable clone of the project module cache.
func (p Policy) GoModCache() string { return p.LangCache("gomodcache") }

// SettingsPath is where the launcher writes the srt settings file.
func (p Policy) SettingsPath() string { return filepath.Join(p.in.RunTmp, "srt-settings.json") }

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

type srtSettings struct {
	Network    srtNetwork    `json:"network"`
	Filesystem srtFilesystem `json:"filesystem"`
	Weaker     bool          `json:"enableWeakerNetworkIsolation"`
}

type srtNetwork struct {
	AllowedDomains    []string `json:"allowedDomains"`
	DeniedDomains     []string `json:"deniedDomains"`
	AllowUnixSockets  []string `json:"allowUnixSockets"`
	AllowLocalBinding bool     `json:"allowLocalBinding"`
}

type srtFilesystem struct {
	DenyRead   []string `json:"denyRead"`
	AllowRead  []string `json:"allowRead"`
	AllowWrite []string `json:"allowWrite"`
	DenyWrite  []string `json:"denyWrite"`
}

// unixSockets is srt's allowUnixSockets: with loopback binding on (D-103),
// unix sockets under the Run's own TMPDIR and run directory only, so project
// tests can bind one under t.TempDir() while sockets elsewhere (an SSH agent,
// Docker) stay out of reach. Off, none.
func (p Policy) unixSockets() []string {
	if !p.in.LocalBind {
		return []string{}
	}
	out := []string{p.RunTmp()}
	if t := p.Tmp(); t != "" && t != p.RunTmp() {
		out = append(out, t)
	}
	return out
}

// SettingsJSON renders the srt settings deterministically.
func (p Policy) SettingsJSON() ([]byte, error) {
	streamRead, streamWrite := ownStreams()
	s := srtSettings{
		Network: srtNetwork{
			AllowedDomains:    p.AllowedHosts(),
			DeniedDomains:     []string{},
			AllowUnixSockets:  p.unixSockets(),
			AllowLocalBinding: p.in.LocalBind,
		},
		Filesystem: srtFilesystem{
			DenyRead:   p.DenyReadPaths(),
			AllowRead:  append(p.AllowReadPaths(), streamRead...),
			AllowWrite: append([]string{p.in.RunTmp, p.in.SessionRepo}, streamWrite...),
			DenyWrite:  p.DenyWritePaths(),
		},
		Weaker: true,
	}
	s.Filesystem.AllowWrite = append(append(s.Filesystem.AllowWrite, nonEmpty(p.in.ShortTmp)...), nonEmpty(p.in.CacheRoot)...)
	for _, d := range p.in.CacheDirs {
		s.Filesystem.AllowWrite = append(s.Filesystem.AllowWrite, d)
	}
	sort.Strings(s.Filesystem.AllowWrite)
	return json.MarshalIndent(s, "", "  ")
}

func nonEmpty(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}
