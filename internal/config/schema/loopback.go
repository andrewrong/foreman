package schema

// LoopbackAddrs lists the loopback addresses the configuration gives to live
// services: foremand's API, foreman web and every prod http_allow URL (D-650).
func LoopbackAddrs(eff *Effective) []string {
	out := []string{eff.Runtime.API.Listen, eff.Runtime.Web.Listen}
	for _, p := range eff.Projects {
		for _, h := range p.Prod.HTTPAllow {
			out = append(out, h.URL)
		}
	}
	return out
}
