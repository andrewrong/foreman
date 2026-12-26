package configedit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// ImageCheckEvery is how seldom the registry is asked about a service's images.
const ImageCheckEvery = 24 * time.Hour

// ImageWay is what the upgrade notices need from docker (dockerway.Way).
type ImageWay interface {
	// PendingImages lists "ref@digest" for each pulled image of the service
	// whose tag has another digest at the registry than the local image.
	PendingImages(ctx context.Context, s *services.Service) []string
	// UpgradeImages pulls those images and recreates the project, putting the
	// old images back when it does not come up; the error says what happened.
	UpgradeImages(ctx context.Context, s *services.Service, items []string) error
}

// Upgrades tells the owner that a newer version of an external program or of a
// docker image is there and applies it only on a yes (D-476). Nothing is
// upgraded unasked; a no is final for that very version.
type Upgrades struct {
	Home  string // where the keeper round deadline is extended (D-628)
	Clock clock.Clock
	Owner Owner
	// Images is the docker side; nil leaves docker services alone.
	Images ImageWay
	// Notify tells the owner what happened (Chinese).
	Notify func(msg string)
	// Restart restarts one service and reports it to the owner itself.
	Restart func(ctx context.Context, s *services.Service)
}

// upgradeState is <service dir>/run/upgrade.json: the newest version offered,
// its ask, and when the registry was last asked.
type upgradeState struct {
	Identity string    `json:"identity,omitempty"`
	Items    []string  `json:"items,omitempty"`
	AskID    string    `json:"ask_id,omitempty"`
	Sent     bool      `json:"sent,omitempty"`
	Done     bool      `json:"done,omitempty"`
	Checked  time.Time `json:"checked,omitempty"`
}

// Poll is run by the keeper each round over all services.
func (u *Upgrades) Poll(ctx context.Context, all []*services.Service) {
	for _, s := range all {
		file := filepath.Join(s.Dir, "run", "upgrade.json")
		var st upgradeState
		if raw, err := os.ReadFile(file); err == nil {
			_ = json.Unmarshal(raw, &st)
		}
		before := st
		u.look(ctx, s, &st)
		u.settle(ctx, s, &st)
		if !reflect.DeepEqual(st, before) {
			raw, _ := json.Marshal(st)
			_ = os.MkdirAll(filepath.Dir(file), 0o755)
			_ = os.WriteFile(file, raw, 0o600)
		}
	}
}

// look opens an ask when there is a version the owner has not been asked about.
func (u *Upgrades) look(ctx context.Context, s *services.Service, st *upgradeState) {
	switch s.Way {
	case "external":
		if now, changed := supervise.ProgramUpdate(s.Dir); changed && now.ID() != st.Identity {
			*st = upgradeState{Identity: now.ID()}
			st.AskID = askID(s, st.Identity)
		}
	case "docker":
		open := st.AskID != "" && !st.Done
		if u.Images == nil || services.CurrentSHA(s) == "" || open || u.Clock.Now().Before(st.Checked.Add(ImageCheckEvery)) {
			return
		}
		st.Checked = u.Clock.Now()
		items := u.Images.PendingImages(ctx, s)
		sort.Strings(items)
		if id := strings.Join(items, ","); id != "" && id != st.Identity {
			*st = upgradeState{Identity: id, Items: items, Checked: st.Checked}
			st.AskID = askID(s, id)
		}
	}
}

// settle sends the open ask and carries out the answer.
func (u *Upgrades) settle(ctx context.Context, s *services.Service, st *upgradeState) {
	if st.AskID == "" || st.Done {
		return
	}
	if !st.Sent {
		if u.Owner.Ask(ctx, u.question(s, *st)) != nil {
			return // the next round asks again
		}
		st.Sent = true
		return
	}
	answer, err := u.Owner.Answer(ctx, st.AskID)
	if err != nil || (answer != "apply" && answer != "reject") {
		return
	}
	st.Done = true // before acting: a failed upgrade is told, never retried unasked
	if answer == "reject" {
		return
	}
	if s.Way == "external" {
		u.Restart(ctx, s)
		return
	}
	what := strings.Join(st.Items, "、")
	defer supervise.Long(u.Home, u.Clock, s.LongestDeploy(false))()
	if err := u.Images.UpgradeImages(ctx, s, st.Items); err != nil {
		u.Notify(fmt.Sprintf("服务 %s 的镜像升级失败（%s）：%v", s.Name, what, err))
		return
	}
	u.Notify(fmt.Sprintf("服务 %s 已升级镜像（%s）并重新创建容器", s.Name, what))
}

func askID(s *services.Service, identity string) string {
	sum := sha256.Sum256([]byte(identity))
	return "keeper-up-" + s.Name + "-" + hex.EncodeToString(sum[:4])
}

func (u *Upgrades) question(s *services.Service, st upgradeState) ask.Ask {
	a := ask.Ask{ID: st.AskID, HItem: "keeper", Subject: s.Name, Category: "B", Recommended: "reject"}
	if s.Way == "external" {
		a.Title = fmt.Sprintf("要升级并重启服务 %s 吗？", s.Name)
		a.Situation = fmt.Sprintf("服务 %s 的程序文件已被更新（例如包管理器升级），但正在运行的还是旧进程", s.Name)
		a.What = fmt.Sprintf("重启服务 %s，让它运行磁盘上的新程序", s.Name)
		a.Changes = "选升级：keeper 重启该服务一次（短暂中断），并告诉你结果。选暂不：继续运行旧进程，同一个版本不再打扰你"
		a.Checked = "磁盘上的程序与进程启动时记录的程序（路径、大小、修改时间）不同"
		a.Options = []ask.Option{
			{ID: "apply", Label: "升级并重启", Effect: "重启该服务，运行新程序"},
			{ID: "reject", Label: "暂不", Effect: "继续运行旧进程，不再提醒这个版本"},
		}
		return a
	}
	what := strings.Join(st.Items, "、")
	a.Title = fmt.Sprintf("要升级服务 %s 的镜像吗？", s.Name)
	a.Situation = fmt.Sprintf("服务 %s 用到的镜像在仓库里有了新版本：%s", s.Name, what)
	a.What = fmt.Sprintf("拉取新镜像并重新创建服务 %s 的容器", s.Name)
	a.Changes = "选升级：keeper 拉取新镜像，只重新创建这个服务的容器；起不来就把旧镜像打回原标签并再创建一次（回滚），并告诉你结果。选暂不：什么都不拉，同一个版本不再打扰你"
	a.Checked = "本地镜像的摘要与仓库里同一标签的摘要不同（每天最多查一次，只查直接拉取的镜像，不查本地构建的）"
	a.Options = []ask.Option{
		{ID: "apply", Label: "升级", Effect: "拉取新镜像并重新创建容器，失败则回滚"},
		{ID: "reject", Label: "暂不", Effect: "保持现有镜像，不再提醒这个版本"},
	}
	return a
}
