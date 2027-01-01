package livetrack

import (
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// The verdict kinds of a requirement (D-363): exactly one holds at any time.
// merged_unproven is a state of its own, never folded into done: the change is
// merged but an acceptance item has no recorded proof.
const (
	KindDone            = "done"
	KindInProgress      = "in_progress"
	KindNeedsOwner      = "needs_owner"
	KindDevSession      = "dev_session" // a foreman fault the dev session handles (D-368)
	KindFailedOrDropped = "failed_or_dropped"
	KindMergedUnproven  = "merged_unproven"
)

// Item is one acceptance item of the requirement's spec.
type Item struct{ ID, Verify, Detail string }

// Facts are what work.db recorded about a requirement; Judge reads nothing else.
type Facts struct {
	ID, Title, Goal string
	State           string    // blueprint state; "done" of a legacy requirement counts as merged and live
	Since           time.Time // when the requirement entered State; zero = never recorded
	Reason          string    // why it was dropped or handed off
	WaitCause       string    // why it has not started, as the scheduler last saw it (D-729)
	PR              int
	Submitted       time.Time // the first run of the requirement
	Merged          bool
	MergedAt        time.Time
	MergeSHA        string
	Files           []string
	Live            bool
	LiveAt          time.Time
	LiveCommit      string
	Items           []Item
	CheckNote       string // note of the latest passed check run: which executed items passed
	ReviewOK        bool   // the reviewer approved the pull request
	Fault           bool   // handed off because foreman itself failed (D-368)
}

// Proof is the recorded evidence of one acceptance item (OK) or its absence.
type Proof struct {
	ID, Verify, Text string
	OK               bool
}

// Verdict is the answer to "did requirement X finish properly".
type Verdict struct {
	Facts
	Kind     string
	Proofs   []Proof
	Unproven []string
	Next     string // in_progress: what it waits on; needs_owner: the decision; failed: the reason
}

// Judge maps the recorded facts to exactly one verdict kind. Done needs the merge,
// the live version containing it, and a proof for every acceptance item.
func Judge(f Facts) Verdict {
	v := Verdict{Facts: f, Proofs: proofs(f)}
	for _, p := range v.Proofs {
		if !p.OK && f.Merged { // before the merge nothing is unproven yet, it is still to come
			v.Unproven = append(v.Unproven, p.ID)
		}
	}
	switch {
	case f.State == "dropped" || f.State == "rejected":
		v.Kind = KindFailedOrDropped
		v.Next = strings.TrimSpace(f.Reason)
		if v.Next == "" {
			v.Next = map[string]string{"dropped": "已放弃", "rejected": "intake 已拒绝"}[f.State]
		}
	case f.Merged && len(v.Unproven) > 0:
		v.Kind = KindMergedUnproven
		v.Next = fmt.Sprintf("已合并但 %d 项验收未证明：%s", len(v.Unproven), strings.Join(v.Unproven, "、"))
	case f.Merged && !f.Live:
		v.Kind, v.Next = KindInProgress, "已合并，等待线上服务带上该提交"
	case f.Merged:
		v.Kind = KindDone
	case f.State == "handed_off" && f.Fault:
		v.Kind = KindDevSession
		v.Next = "foreman 自身故障，开发会话处理中，你无需操作（foreman continue " + f.ID + " 继续，foreman cancel " + f.ID + " 放弃）"
		if f.Reason != "" {
			v.Next += "；失败原因：" + f.Reason
		}
	case f.State == "handed_off":
		v.Kind = KindNeedsOwner
		v.Next = "已转人工"
		if f.Reason != "" {
			v.Next += "：" + f.Reason
		}
		v.Next += "；需你选择：重试（foreman continue " + f.ID + "）或放弃"
	case strings.HasPrefix(f.State, "hold_"):
		v.Kind, v.Next = KindNeedsOwner, holdNeed(f.State)
	default:
		v.Kind, v.Next = KindInProgress, waitOf(f)
	}
	return v
}

func holdNeed(state string) string {
	return map[string]string{
		"hold_cost":      "成本超过上限，需你决定是否加预算",
		"hold_turns":     "对话轮数超过上限，需你决定是否继续",
		"hold_review":    "评审反复未通过，需你决定如何处理",
		"hold_env":       "环境问题，需你处理后继续",
		"hold_guardrail": "改动触及护栏，需你批准",
		"hold_privacy":   "放行标记盖着疑似密钥，需你判断",
	}[state]
}

func waitOf(f Facts) string {
	if f.WaitCause != "" {
		if f.State == "waiting" {
			return f.WaitCause + "（waiting）"
		}
		return f.WaitCause
	}
	switch f.State {
	case "", "drafted", "queued":
		return "排队等待开始开发"
	case "coding":
		return "等待开发会话完成"
	case "checking":
		return "等待本地检查（测试与验收命令）"
	case "reviewing":
		return "等待 reviewer 审查"
	case "ci_wait":
		return "等待 CI 结果"
	case "merging":
		return "等待合并"
	case "waiting":
		return map[string]string{"deps": "等待前置需求合并", "quota": "等待开工条件满足（原因尚未记录）", "infra": "等待基础设施恢复", "access": "等待访问授权"}[f.Reason] + "（waiting）"
	}
	return "状态 " + f.State
}

// proofs gives one entry per acceptance item. An executed item (test, command)
// is proven by the passed check run naming it; a ci item by the merge itself,
// which the merge gate allows only once each of its jobs succeeded on the head
// (D-296); a reading item by the reviewer's approval.
func proofs(f Facts) []Proof {
	var out []Proof
	for _, it := range f.Items {
		p := Proof{ID: it.ID, Verify: it.Verify, Text: "未证明：没有验收记录"}
		detail := strings.TrimSpace(it.Detail)
		switch it.Verify {
		case "test", "command":
			if model.AcceptancePassed(f.CheckNote, it.ID) {
				label := map[string]string{"test": "测试", "command": "命令"}[it.Verify]
				p.OK, p.Text = true, label+" "+detail+" 通过"
			}
		case "ci":
			var jobs []string
			for _, j := range model.CIJobs(detail) {
				jobs = append(jobs, "CI "+j+" success")
			}
			if f.Merged && len(jobs) > 0 {
				p.OK, p.Text = true, strings.Join(jobs, "；")
			}
		case "reading":
			if f.ReviewOK {
				p.OK, p.Text = true, "审查通过（reading）"
			}
		}
		out = append(out, p)
	}
	return out
}

// Terminal reports whether the verdict needs nobody any more.
func (v Verdict) Terminal() bool { return v.Kind == KindDone || v.Kind == KindFailedOrDropped }
