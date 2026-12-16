package configedit

import (
	"context"
	"fmt"
	"os"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// editPlan is e applied to the file it targets, not yet written.
type editPlan struct {
	target string // "": services.toml; else the service's env file (D-461)
	cur    string
	after  string
}

// planEdit applies e to the file it belongs to and judges the result: for an
// env.X edit on an env_file service that is the env file (services.toml stays
// as it is), otherwise services.toml with the keeper's own check.
func (ed *Editor) planEdit(ctx context.Context, e services.Edit) (editPlan, error) {
	toml, err := os.ReadFile(ed.servicesFile())
	if err != nil {
		return editPlan{}, err
	}
	m, err := ed.Services()
	if err != nil {
		return editPlan{}, err
	}
	if file, ok := services.EnvFileEdit(ed.Home, m, e); ok {
		cur, err := os.ReadFile(file)
		if err != nil {
			return editPlan{}, err
		}
		after, err := services.ApplyEnvFileEdit(string(cur), e)
		if err == nil {
			err = services.CheckEnvFileEdit(ed.Home, string(toml), file, string(cur), after, e)
		}
		return editPlan{file, string(cur), after}, err
	}
	after, err := services.ApplyEdit(string(toml), e)
	if err == nil {
		err = services.CheckEdit(ed.Home, string(toml), after, e)
	}
	if err == nil && ed.CheckServices != nil {
		err = ed.CheckServices(ctx, []byte(after))
	}
	return editPlan{"", string(toml), after}, err
}

// targetFile is the file st's edit writes.
func (ed *Editor) targetFile(st state) string {
	if st.Target != "" {
		return st.Target
	}
	return ed.servicesFile()
}

func noChange(p editPlan) error {
	if p.after == p.cur {
		return fmt.Errorf("提议的值与现状相同")
	}
	return nil
}
