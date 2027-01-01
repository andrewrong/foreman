package keepercmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/keeper/configedit"
	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// ProposeCapability is the window-cap capability a requirement window files a
// config proposal with: its sandbox may not write keeper's inbox (D-727).
const ProposeCapability = "config-propose"

// WindowProposal is everything a window may say about a proposal. Who proposes
// it is not part of it: the daemon names the calling window.
type WindowProposal struct {
	NewService bool   `json:"new_service,omitempty"`
	Service    string `json:"service"`
	Key        string `json:"key,omitempty"`
	Value      string `json:"value,omitempty"`
	Reason     string `json:"reason"`
	Block      string `json:"block,omitempty"`
}

// allowService may refuse the service a proposal is about.
type allowService func(*services.Service, *schema.Effective) error

// QueueProposal judges a proposal as the keeper will and puts it into keeper's
// inbox, where it waits for the owner's tap (D-377, D-467); the id it returns
// names it. `foreman config propose|propose-service` and the daemon acting for
// a window both come through here, so both accept the same proposals.
func QueueProposal(home string, e services.Edit, newService bool, allow allowService) (string, error) {
	judge := func(all map[string]*services.Service, eff *schema.Effective) error {
		s := all[e.Service]
		switch {
		case s == nil:
			return fmt.Errorf("no service %q declared", e.Service)
		case allow != nil:
			return allow(s, eff)
		}
		return nil
	}
	var id string
	var err error
	if newService {
		// D-467: its own loader with the projects has the last word.
		id, err = configedit.Propose(home, e, func(after []byte) error {
			all, eff, err := LoadWithServices(home, nil, after)
			if err != nil {
				return err
			}
			return judge(all, eff)
		})
	} else {
		if err = e.Validate(); err != nil {
			return "", err
		}
		all, eff, lerr := Load(home)
		if lerr != nil {
			return "", lerr
		}
		if err = judge(all, eff); err != nil {
			return "", err
		}
		id, err = configedit.NewID()
	}
	if err != nil {
		return "", err
	}
	return id, deploy.Enqueue(home, deploy.Request{ID: id, Edit: &e})
}

// WindowPropose is the daemon side of ProposeCapability (D-727): it takes a
// WindowProposal of window, allows only a service of the window's project, and
// returns the proposal's id.
func WindowPropose(home string) func(ctx context.Context, window, project, input string) (string, error) {
	return func(_ context.Context, window, project, input string) (string, error) {
		p, err := decodeProposal(input)
		if err != nil {
			return "", err
		}
		e := services.Edit{Service: p.Service, Key: p.Key, Value: p.Value, Reason: p.Reason, Block: p.Block, Proposer: "window " + window}
		return QueueProposal(home, e, p.NewService, func(s *services.Service, eff *schema.Effective) error {
			if repo := eff.Projects[project].GitHubRepo; repo == "" || !strings.EqualFold(s.Repo, repo) {
				return fmt.Errorf("服务 %s 不属于项目 %s；需求窗口只能为本项目的服务提议", e.Service, project)
			}
			return nil
		})
	}
}

// decodeProposal refuses anything that is not exactly one proposal.
func decodeProposal(input string) (p WindowProposal, err error) {
	d := json.NewDecoder(bytes.NewReader([]byte(input)))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, fmt.Errorf("不是一条配置提议：%w", err)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return p, errors.New("不是一条配置提议：后面还有内容")
	}
	if p.NewService && (p.Key != "" || p.Value != "") || !p.NewService && p.Block != "" {
		return p, errors.New("不是一条配置提议：新服务只带服务段，改配置只带键和值")
	}
	return p, nil
}
