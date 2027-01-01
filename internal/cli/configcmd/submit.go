package configcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/ops/window"
)

// submit files a proposal and returns its id. A requirement window's sandbox
// may not write keeper's inbox, so there foremand judges and queues it (D-727);
// everywhere else this process does.
func submit(home string, e services.Edit, newService bool) (string, error) {
	role := os.Getenv("FOREMAN_ROLE")
	if _, err := window.ProjectOf(home, role); err != nil { // no requirement window
		return keepercmd.QueueProposal(home, e, newService, nil)
	}
	raw, err := json.Marshal(keepercmd.WindowProposal{NewService: newService,
		Service: e.Service, Key: e.Key, Value: e.Value, Reason: e.Reason, Block: e.Block})
	if err != nil {
		return "", err
	}
	id, err := client.WindowCap(context.Background(), server.SocketPath(home), role, keepercmd.ProposeCapability, "", string(raw))
	if errors.Is(err, client.ErrDaemonDown) {
		return "", fmt.Errorf("%w; nothing was proposed", err)
	}
	return id, err
}
