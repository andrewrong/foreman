package configcmd

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

var crewRef = regexp.MustCompile(`CREW_[A-Z0-9_]*[A-Z0-9]`)

// crewWarnings lists, in Chinese, every CREW_* name in the commands of
// services.toml (servicesText, or the live file when nil) and in
// config/env/*.env of home (D-616). They are the retired agent-crew names the
// keeper still exports as aliases; the warning shows when the live config no
// longer needs them. Comment lines are not references. Never an error.
func crewWarnings(home string, servicesText []byte) []string {
	if servicesText == nil {
		servicesText, _ = os.ReadFile(filepath.Join(home, "config", "services.toml"))
	}
	out := crewLines("services.toml", servicesText)
	envs, _ := filepath.Glob(filepath.Join(home, "config", "env", "*.env"))
	sort.Strings(envs)
	for _, f := range envs {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		out = append(out, crewLines(filepath.Join("env", filepath.Base(f)), b)...)
	}
	return out
}

func crewLines(name string, text []byte) []string {
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(text))
	sc.Buffer(nil, 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, m := range crewRef.FindAllString(line, -1) {
			out = append(out, fmt.Sprintf("警告：%s:%d 仍引用旧名 %s，请改用 %s", name, n, m, "KEEPER_"+strings.TrimPrefix(m, "CREW_")))
		}
	}
	return out
}
