package tools

import (
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/config/schema"
)

// access is the access this caller gets on db: run sessions never write.
func access(db schema.Database, c caller) string {
	if c.run || db.Access != "rw" {
		return "ro"
	}
	return "rw"
}

func (b *Broker) httpNames(p *schema.Project, project string) []string {
	seen := map[string]bool{}
	for n := range b.Health(project) {
		seen[n] = true
	}
	for _, h := range p.Prod.HTTPAllow {
		seen[h.Name] = true
	}
	var names []string
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// logNames are the services whose log can be read: the project's declared ones
// then keeper's for it, each once (D-473).
func (b *Broker) logNames(p *schema.Project, project string) []string {
	var names []string
	seen := map[string]bool{}
	add := func(n string) {
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	for _, s := range p.Services {
		add(s.Name)
	}
	if b.Keeper != nil {
		for _, k := range b.Keeper(project) {
			add(k.Name)
		}
	}
	return names
}

// list names what can be asked for; it shows no path, locator or URL (PR-6).
func (b *Broker) list(p *schema.Project, r Request, c caller) outcome {
	var sb strings.Builder
	sb.WriteString("log services:\n")
	logs := b.logNames(p, r.Project)
	for _, n := range logs {
		sb.WriteString("  " + n + "\n")
	}
	sb.WriteString("databases:\n")
	for _, db := range p.Databases {
		acc := access(db, c)
		if db.Kind != "sqlite" && db.Kind != "postgres" {
			acc = "unsupported"
		}
		sb.WriteString("  " + db.Name + " (" + db.Kind + ", " + acc + ")\n")
	}
	sb.WriteString("http:\n")
	names := b.httpNames(p, r.Project)
	for _, n := range names {
		sb.WriteString("  " + n + "\n")
	}
	return outcome{text: strings.TrimRight(sb.String(), "\n"), access: "-", rows: len(logs) + len(p.Databases) + len(names)}
}
