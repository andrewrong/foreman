package secrets

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// ErrEnvKey means the env file has no line for the requested key.
var ErrEnvKey = errors.New("secrets: key not found in env file")

// ReadEnvKey reads key from the service env file dir/file (D-335, PR-10): dir
// passes CheckDir, the file passes the D-026 file checks. A missing file or
// key is an error with no fallback; error text names the file and key only.
func (c Checker) ReadEnvKey(dir, file, key string) (Secret, error) {
	if !validName(file) {
		return Secret{}, fmt.Errorf("%w: %q", ErrBadName, file)
	}
	if err := c.CheckDir(dir); err != nil {
		return Secret{}, err
	}
	b, err := c.readChecked(filepath.Join(dir, file))
	if err != nil {
		return Secret{}, err
	}
	v, ok := ParseEnv(string(b))[key]
	if !ok {
		return Secret{}, fmt.Errorf("%w: %s in %s", ErrEnvKey, key, file)
	}
	return Secret{v: v}, nil
}

// ReadEnvKey reads key from dir/file as the current user.
func ReadEnvKey(dir, file, key string) (Secret, error) { return Checker{}.ReadEnvKey(dir, file, key) }

// ParseEnv parses the service env format: one KEY=VALUE per line, split at
// the first "=" with both sides trimmed; blank lines, lines without "=" and
// lines starting with "#" are skipped; one pair of matching quotes around the
// value is removed; there is no export prefix and no variable expansion; the
// last line of a repeated key wins. It is hand-written because the common
// dotenv libraries accept "export" and expand variables, which the services'
// own readers do not.
func ParseEnv(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(k)] = unquote(strings.TrimSpace(v))
	}
	return out
}

func unquote(v string) string {
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		return v[1 : len(v)-1]
	}
	return v
}
