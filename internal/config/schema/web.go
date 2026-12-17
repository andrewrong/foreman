package schema

// web checks the [web] section (D-490): listen must be loopback.
func (c *checker) web(w Web) {
	if err := CheckLoopbackListen(w.Listen); err != nil {
		c.bad("web.listen", "%v", err)
	}
}
