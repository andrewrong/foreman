package onboard

import (
	"slices"
	"strings"
)

// itemName names the OB items for the owner; another id has none.
func itemName(id string) string {
	return map[string]string{"OB-4": "全局敏感词表", "OB-5": "项目敏感词表", "OB-6": "出站隐私闸门", "OB-7": "密钥扫描 workflow", "OB-8": "隐私基线"}[id]
}

// Unserved says why project is not served, each failed item with who must act;
// "" when it is served (D-729).
func (o *Onboarding) Unserved(project string) string {
	st := o.get(project)
	if st == nil {
		return "接入检查还没跑完（启动后第一轮），跑完自动继续"
	}
	var parts []string
	for _, r := range failed(st.current(project)) {
		name := r.ID
		if n := itemName(r.ID); n != "" {
			name += " " + n
		}
		parts = append(parts, name+"未通过（"+trunc(strings.ToValidUTF8(r.Detail, ""), 300)+"），由 "+r.Actor+" 处理")
	}
	return strings.ToValidUTF8(strings.Join(parts, "；"), "")
}

// Cause names what keeps project from being served, the same for every retry:
// an item only a later try can settle (GitHub or git not answering this once)
// does not change the cause while another item fails.
func (o *Onboarding) Cause(project string) string {
	st := o.get(project)
	if st == nil {
		return ""
	}
	var ids, later []string
	for _, r := range failed(st.current(project)) {
		if strings.Contains(r.Actor, "稍后重试") {
			later = append(later, r.ID)
		} else {
			ids = append(ids, r.ID)
		}
	}
	if len(ids) == 0 {
		ids = later
	}
	slices.Sort(ids)
	return strings.Join(ids, "+")
}

// Unsettled lists the projects whose latest check has a failed item, which is
// what makes Served false, each with those items. Unchecked items block nothing
// and are not listed (D-546, amending D-428). A project held by broken word
// lists is not listed: tellLists has already told of it.
func (o *Onboarding) Unsettled() map[string]string {
	o.mu.Lock()
	var names []string
	for n := range o.state {
		names = append(names, n)
	}
	o.mu.Unlock()
	out := map[string]string{}
	for _, n := range names {
		if o.get(n).listsErr() == nil && !o.Served(n) {
			out[n] = o.Unserved(n)
		}
	}
	return out
}
