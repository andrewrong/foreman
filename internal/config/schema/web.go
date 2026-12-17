package schema

import "strings"

// web checks the [web] section (D-490). An empty allowed_logins or host is
// valid here: foreman web itself refuses to start without them.
func (c *checker) web(w Web) {
	if err := CheckLoopbackListen(w.Listen); err != nil {
		c.bad("web.listen", "%v", err)
	}
	for _, l := range w.AllowedLogins {
		if strings.TrimSpace(l) == "" || strings.ContainsAny(l, " \t\r\n") {
			c.bad("web.allowed_logins", "invalid login %q", l)
		}
	}
	if strings.ContainsAny(w.Host, "/:@ \t\r\n") {
		c.bad("web.host", "%q must be a bare host name", w.Host)
	}
}
