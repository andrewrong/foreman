package model

import (
	"reflect"
	"testing"
)

// test:node-install-commands (D-531): which simple commands of an acceptance
// line install node dependencies, found through the shell parser.
func TestNodeInstallCommands(t *testing.T) {
	cases := []struct {
		cmd  string
		want []string
	}{
		{"pnpm install --frozen-lockfile && pnpm --dir web exec vitest run test/a.test.tsx -t 'auto refresh'", []string{"pnpm install"}},
		{"pnpm --dir web install", []string{"pnpm install"}},
		{"pnpm -C web i", []string{"pnpm i"}},
		{"pnpm --filter web add left-pad", []string{"pnpm add"}},
		{"npm ci", []string{"npm ci"}},
		{"npm --prefix web install", []string{"npm install"}},
		{"yarn add react", []string{"yarn add"}},
		{"corepack pnpm install", []string{"pnpm install"}},
		{"cd web && (npm i; true)", []string{"npm i"}},
		{"make gen | pnpm install", []string{"pnpm install"}},
		{"pnpm exec vitest run", nil},
		{"pnpm run install-x", nil},
		{"pnpm --dir web exec vitest run -t 'pnpm install'", nil},
		{"pnpm --dir web exec vitest run -t install", nil},
		{"echo pnpm install", nil},
		{"pnpm exec install", nil},
		{"pnpm test", nil},
		{"go test ./... && pip install x", nil},
		{"pnpm install '", nil},
	}
	for _, c := range cases {
		if got := NodeInstallCommands(c.cmd); !reflect.DeepEqual(got, c.want) {
			t.Errorf("NodeInstallCommands(%q) = %v, want %v", c.cmd, got, c.want)
		}
	}
}
