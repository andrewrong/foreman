package policy

import (
	"context"
	"log/slog"
	"slices"
	"sort"
	"sync"
)

// ToolGrants holds, per project, the toolchain directories its own tools need
// (D-383). The set is recomputed when the project is added, when a toolchain
// file changes on its default branch, and when an acceptance program names a new
// tool; each directory is logged once per project with the tool and the source
// that asked for it.
type ToolGrants struct {
	log     *slog.Logger
	pr      Prober
	secrets []string

	mu       sync.Mutex
	base     map[string][]ToolUse // from the tree and the commands
	extra    map[string][]ToolUse // from acceptance programs
	granted  map[string][]ToolDir
	reported map[string]bool // log lines already written
}

// NewToolGrants returns an empty store that asks pr and refuses extraSecrets.
func NewToolGrants(log *slog.Logger, pr Prober, extraSecrets []string) *ToolGrants {
	return &ToolGrants{log: log, pr: pr, secrets: extraSecrets,
		base: map[string][]ToolUse{}, extra: map[string][]ToolUse{},
		granted: map[string][]ToolDir{}, reported: map[string]bool{}}
}

// Refresh recomputes project's tool set from its tree and commands (l0, ci).
func (g *ToolGrants) Refresh(ctx context.Context, project string, tree ToolTree, commands [][]string) {
	if g == nil {
		return
	}
	uses := ToolUses(tree, commands)
	g.mu.Lock()
	g.base[project] = uses
	g.mu.Unlock()
	g.resolve(ctx, project)
}

// AddPrograms adds programs named by source (an acceptance item) to project.
func (g *ToolGrants) AddPrograms(ctx context.Context, project, source string, programs []string) {
	if g == nil {
		return
	}
	var us []ToolUse
	for _, p := range programs {
		for _, c := range commandTools([]string{p}) {
			us = append(us, ToolUse{Tool: c.tool, Source: source})
		}
	}
	g.mu.Lock()
	g.extra[project] = append(g.extra[project], us...)
	g.mu.Unlock()
	g.resolve(ctx, project)
}

// Paths are the directories granted read-only to project's runs.
func (g *ToolGrants) Paths(project string) []string {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return ToolDirPaths(g.granted[project])
}

// Granted lists project's grants with their tool and source.
func (g *ToolGrants) Granted(project string) []ToolDir {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.granted[project])
}

func (g *ToolGrants) resolve(ctx context.Context, project string) {
	g.mu.Lock()
	uses := append(slices.Clone(g.base[project]), g.extra[project]...)
	g.mu.Unlock()
	via := map[string]string{}
	var tools []string
	for _, u := range uses {
		if u.Mise {
			g.once("mise\x00"+project+"\x00"+u.Tool, func() {
				g.log.Info("tool is provided by mise, its directories come from mise", "project", project, "tool", u.Tool, "via", u.Source)
			})
			continue
		}
		if _, ok := via[u.Tool]; !ok {
			via[u.Tool] = u.Source
			tools = append(tools, u.Tool)
		}
	}
	sort.Strings(tools)
	granted, skipped := DiscoverToolDirs(ctx, g.pr, tools, g.secrets)
	for _, d := range granted {
		d := d
		g.once("grant\x00"+project+"\x00"+d.Dir, func() {
			g.log.Info("toolchain directory is readable in the sandbox", "project", project, "tool", d.Tool,
				"via", via[d.Tool], "class", d.Class, "dir", d.Dir, "source", d.Source)
		})
	}
	for _, s := range skipped {
		g.once("skip\x00"+project+"\x00"+s.Tool+"\x00"+s.Dir+"\x00"+s.Reason, func() {
			g.log.Warn("toolchain directory not granted", "project", project, "tool", s.Tool,
				"via", via[s.Tool], "dir", s.Dir, "source", s.Source, "reason", s.Reason)
		})
	}
	g.mu.Lock()
	g.granted[project] = granted
	g.mu.Unlock()
}

// once runs fn the first time key is seen.
func (g *ToolGrants) once(key string, fn func()) {
	g.mu.Lock()
	seen := g.reported[key]
	g.reported[key] = true
	g.mu.Unlock()
	if !seen {
		fn()
	}
}
