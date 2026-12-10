package policy

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func envValue(env []string, name string) (string, bool) {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v, true
		}
	}
	return "", false
}

// TestSandboxEnvCarriesSdkRoot (D-366): the Command Line Tools cc is the bare
// clang driver, which finds no C headers without SDKROOT; the session
// environment carries the SDK directory the policy was given, and a credential
// cannot use the name.
func TestSandboxEnvCarriesSdkRoot(t *testing.T) {
	in := base(t)
	sdk := filepath.Join(filepath.Dir(in.SessionRepo), "sdk")
	if err := os.MkdirAll(sdk, 0o700); err != nil {
		t.Fatal(err)
	}
	in.SDKRoot = sdk
	got, ok := envValue(mustNew(t, in).Env(), "SDKROOT")
	if !ok || got != sdk {
		t.Errorf("SDKROOT = %q (set %v), want %q", got, ok, sdk)
	}
	in.TestCreds = []TestCred{{Name: "SDKROOT", Value: "/elsewhere"}}
	if _, err := New(in); err == nil {
		t.Error("a credential named SDKROOT was accepted")
	}
	in.TestCreds = nil
	in.SDKRoot = "relative/sdk"
	if _, err := New(in); err == nil {
		t.Error("a relative SDKRoot was accepted")
	}
}

// TestSandboxSdkRootDefaultOnDarwin (D-366): without an explicit SDKRoot a
// macOS policy resolves the Command Line Tools SDK itself, so every launch
// site (session, L0, onboarding trial, warm) gets headers without plumbing; the
// directory holds the C headers the bare cc looks for.
func TestSandboxSdkRootDefaultOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	sdk := DarwinSDKRoot()
	if sdk == "" {
		t.Skip("no Command Line Tools SDK on this machine")
	}
	if _, err := os.Stat(filepath.Join(sdk, "usr", "include", "stdio.h")); err != nil {
		t.Fatalf("resolved SDK %s has no stdio.h: %v", sdk, err)
	}
	got, ok := envValue(mustNew(t, base(t)).Env(), "SDKROOT")
	if !ok || got != sdk {
		t.Errorf("default SDKROOT = %q (set %v), want %q", got, ok, sdk)
	}
}
