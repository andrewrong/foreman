package window

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/ops/wincap"
)

type herdrTab struct {
	Label     string `json:"label"`
	TabID     string `json:"tab_id"`
	Workspace string `json:"workspace_id"`
}

type herdrPane struct {
	PaneID string `json:"pane_id"`
	TabID  string `json:"tab_id"`
	Agent  string `json:"agent"`
}

type herdr struct {
	e    Env
	path string
}

// call runs one herdr command and decodes the "result" object into out.
func (h herdr) call(out any, args ...string) error {
	raw, err := h.e.Output(h.path, args...)
	if err != nil {
		return fmt.Errorf("herdr %s: %w", strings.Join(args[:2], " "), err)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, &struct {
		Result any `json:"result"`
	}{out}); err != nil {
		return fmt.Errorf("herdr %s: %w", strings.Join(args[:2], " "), err)
	}
	return nil
}

// open shows window id: it switches to the tab of a running one, or starts
// `window _exec` in a herdr tab labelled id.
func open(id string, cont bool, e Env) error {
	w, err := load(e.Home, id)
	if err != nil {
		return err
	}
	m, err := loadMachine(e)
	if err != nil {
		return err
	}
	running, err := live(e, m, id)
	if err != nil {
		return err
	}
	path, err := e.LookPath(m.Herdr)
	if err != nil {
		return fmt.Errorf("找不到 herdr（%w）；在终端里直接运行：%s", err, execLine(e, m, id, cont))
	}
	h := herdr{e, path}
	var tabs struct {
		Tabs []herdrTab `json:"tabs"`
	}
	if err := h.call(&tabs, "tab", "list"); err != nil {
		return err
	}
	if running {
		i := slices.IndexFunc(tabs.Tabs, func(t herdrTab) bool { return t.Label == id })
		if i < 0 {
			return fmt.Errorf("%s 已在运行（claude agents 里有同名会话），但没有找到它的标签页，不再打开第二个", id)
		}
		return h.focus(tabs.Tabs[i].Workspace, tabs.Tabs[i].TabID)
	}
	// Refuse before a tab is made, so the reason shows where the owner typed.
	if err := checkHold(w.Cwd); err != nil {
		return err
	}
	if cont {
		if _, err := recordedSession(e.Home, id); err != nil {
			return err
		}
	}

	workspace := ""
	if i := slices.IndexFunc(tabs.Tabs, func(t herdrTab) bool { return slices.Contains(m.AnchorTabs, t.Label) }); i >= 0 {
		workspace = tabs.Tabs[i].Workspace
	}
	tab, pane, err := h.idleTab(tabs.Tabs, workspace, id)
	if err != nil {
		return err
	}
	if pane == "" {
		args := []string{"tab", "create"}
		if workspace != "" {
			args = append(args, "--workspace", workspace)
		}
		var made struct {
			Tab  herdrTab  `json:"tab"`
			Root herdrPane `json:"root_pane"`
		}
		if err := h.call(&made, append(args, "--cwd", w.Cwd, "--label", id)...); err != nil {
			return err
		}
		tab, pane = made.Tab.TabID, made.Root.PaneID
		if pane == "" {
			return fmt.Errorf("herdr tab create 没有返回 pane")
		}
	}
	if err := h.call(nil, "pane", "run", pane, execLine(e, m, id, cont)); err != nil {
		return err
	}
	if err := h.call(nil, "pane", "rename", pane, w.Title); err != nil {
		return err
	}
	if err := h.focus(workspace, tab); err != nil {
		return err
	}
	fmt.Fprintf(e.Stdout, "已在 herdr 标签页打开 %s\n", id)
	return nil
}

// idleTab finds a tab labelled id in the workspace whose panes run no agent.
func (h herdr) idleTab(tabs []herdrTab, workspace, id string) (tab, pane string, err error) {
	if workspace == "" {
		return "", "", nil
	}
	var panes struct {
		Panes []herdrPane `json:"panes"`
	}
	if err := h.call(&panes, "pane", "list", "--workspace", workspace); err != nil {
		return "", "", err
	}
	for _, t := range tabs {
		if t.Label != id || t.Workspace != workspace {
			continue
		}
		idle := ""
		for _, p := range panes.Panes {
			if p.TabID != t.TabID {
				continue
			}
			if p.Agent != "" {
				idle = ""
				break
			}
			idle = p.PaneID
		}
		if idle != "" {
			return t.TabID, idle, nil
		}
	}
	return "", "", nil
}

func (h herdr) focus(workspace, tab string) error {
	if workspace != "" {
		if err := h.call(nil, "workspace", "focus", workspace); err != nil {
			return err
		}
	}
	return h.call(nil, "tab", "focus", tab)
}

func shellQuote(s string) string { return wincap.ShellQuote(s) }

// selfLine is how a shell or a hook runs `foreman window <args>` for this home.
func selfLine(e Env, m machine, args string) string {
	return "FOREMAN_HOME=" + shellQuote(e.Home) + " " + shellQuote(m.Foreman) + " window " + args
}

func execLine(e Env, m machine, id string, cont bool) string {
	if cont {
		id += " -c"
	}
	return selfLine(e, m, "_exec "+id)
}
