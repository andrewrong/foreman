package services

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// EnvFilePath is where an env_file value points: relative paths are under
// <home>/config (D-461).
func EnvFilePath(home, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(home, "config", p)
}

// loadEnvFile fills Env from EnvFile; both forms at once are refused so the
// environment has one source.
func (s *Service) loadEnvFile(home string, read func(string) ([]byte, error)) error {
	if s.EnvFile == "" {
		return nil
	}
	if len(s.Env) > 0 {
		return errors.New("env_file and env are exclusive: the environment has one source")
	}
	raw, err := read(EnvFilePath(home, s.EnvFile))
	if err != nil {
		return fmt.Errorf("env_file: %w", err)
	}
	if s.Env, err = ParseEnvFile(string(raw)); err != nil {
		return fmt.Errorf("env_file %s: %w", s.EnvFile, err)
	}
	return nil
}

var errEnvLine = errors.New("not NAME=value")

// ParseEnvFile reads dotenv text: one NAME=value per line, the value being
// everything after the first "=" exactly as written (no trimming, quotes,
// expansion or "export"); blank lines and lines starting with # are skipped.
// Errors name the line, never the value.
func ParseEnvFile(text string) (map[string]string, error) {
	if strings.Contains(text, "\r") {
		return nil, errors.New("CR in the file: use LF line ends")
	}
	out := map[string]string{}
	for i, line := range strings.Split(text, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !envNameRe.MatchString(k) {
			return nil, fmt.Errorf("line %d: %w", i+1, errEnvLine)
		}
		if _, dup := out[k]; dup {
			return nil, fmt.Errorf("line %d: duplicate name %s", i+1, k)
		}
		out[k] = v
	}
	return out, nil
}

// RenderEnvFile is the file ParseEnvFile reads back to exactly env: names
// sorted, values raw. A name or value that could not survive that (a newline,
// CR or NUL in a value, a name that is not an identifier) is an error.
func RenderEnvFile(env map[string]string) (string, error) {
	names := make([]string, 0, len(env))
	for k := range env {
		names = append(names, k)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, k := range names {
		if !envNameRe.MatchString(k) {
			return "", fmt.Errorf("env name %q cannot be written to an env file", k)
		}
		if strings.ContainsAny(env[k], "\r\n\x00") {
			return "", fmt.Errorf("the value of %s has a newline, CR or NUL and cannot be written to an env file", k)
		}
		b.WriteString(k + "=" + env[k] + "\n")
	}
	return b.String(), nil
}
