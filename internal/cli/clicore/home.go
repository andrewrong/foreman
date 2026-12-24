package clicore

import (
	"errors"
	"os"
	"path/filepath"
)

// ForemanHome is the foreman home of this process: FOREMAN_HOME when set, else
// the directory that holds services/foreman/ the running binary lives in
// (D-387). The real path may be .../services/foreman/releases/<sha>/bin/foreman
// and the invoked one .../services/foreman/current/bin/foreman, so both count.
func ForemanHome() (string, error) {
	if h := os.Getenv("FOREMAN_HOME"); h != "" {
		return h, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	paths := []string{exe}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		paths = append(paths, real)
	}
	for _, p := range paths {
		for d := filepath.Dir(p); d != filepath.Dir(d); d = filepath.Dir(d) {
			if filepath.Base(d) == "foreman" && filepath.Base(filepath.Dir(d)) == "services" {
				return filepath.Dir(filepath.Dir(d)), nil
			}
		}
	}
	return "", errors.New("FOREMAN_HOME is not set and the binary is not under <home>/services/foreman")
}
