package window

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
)

type agent struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	State  string `json:"state"`
}

// agents says which sessions are running. herdr's agent status is stale and is
// never used for this (D-373). It is `claude agents --json` plus the registered
// sessions that take messages: inside a requirement window's sandbox, which may
// not look at other processes, claude lists no other interactive session (D-375).
func agents(e Env, m machine) ([]agent, error) {
	claude, err := e.LookPath(m.Claude)
	if err != nil {
		return nil, err
	}
	out, err := e.Output(claude, "agents", "--json")
	if err != nil {
		return nil, fmt.Errorf("claude agents --json: %w", err)
	}
	var as []agent
	if err := json.Unmarshal(out, &as); err != nil {
		return nil, fmt.Errorf("claude agents --json: %w", err)
	}
	reg, err := listening(e.UserHome)
	if err != nil {
		return nil, err
	}
	for _, r := range reg {
		if !slices.ContainsFunc(as, func(a agent) bool { return a.Name == r.Name }) {
			as = append(as, r)
		}
	}
	return as, nil
}

// listening returns the sessions of claude's registry whose message socket
// accepts a connection; nothing is sent over it. The registry's format is
// claude's own and undocumented, so a file that does not parse is skipped.
func listening(userHome string) ([]agent, error) {
	dir := filepath.Join(userHome, ".claude", "sessions")
	files, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claude session registry: %w", err)
	}
	var as []agent
	for _, f := range files {
		if filepath.Ext(f.Name()) != ".json" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			continue // the session ended meanwhile
		}
		var s struct {
			agent
			Socket string `json:"messagingSocketPath"`
		}
		if json.Unmarshal(b, &s) != nil || s.Name == "" || s.Socket == "" {
			continue
		}
		c, err := (&net.Dialer{}).DialContext(context.Background(), "unix", s.Socket)
		if err != nil {
			continue // nobody listens: left behind by a session that ended
		}
		_ = c.Close()
		as = append(as, s.agent)
	}
	return as, nil
}

func live(e Env, m machine, id string) (bool, error) {
	as, err := agents(e, m)
	if err != nil {
		return false, fmt.Errorf("无法确认 %s 是否已在运行，不打开：%w", id, err)
	}
	name := sessionName(id)
	return slices.ContainsFunc(as, func(a agent) bool { return a.Name == name }), nil
}
