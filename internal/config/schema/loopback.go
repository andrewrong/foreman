package schema

import "fmt"

// LoopbackAddrs lists the loopback addresses the configuration gives to live
// services: foremand's API, foreman web, every prod http_allow URL (D-650) and
// every sandbox.deny_loopback_ports port (D-652).
func LoopbackAddrs(eff *Effective) []string {
	out := []string{eff.Runtime.API.Listen, eff.Runtime.Web.Listen}
	for _, p := range eff.Projects {
		for _, h := range p.Prod.HTTPAllow {
			out = append(out, h.URL)
		}
	}
	for _, p := range eff.Runtime.Sandbox.DenyLoopbackPorts {
		out = append(out, fmt.Sprintf("127.0.0.1:%d", p))
	}
	return out
}
