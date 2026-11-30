package schema

import (
	"fmt"
	"net"
	"strconv"
)

// CheckLoopbackListen reports why addr (host:port) is not a loopback TCP
// address foremand may bind (D-140): the lifecycle endpoints carry no
// authentication, so only 127.0.0.1 or localhost with a port in 1..65535
// are accepted.
func CheckLoopbackListen(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%q is not host:port", addr)
	}
	switch host {
	case "127.0.0.1", "localhost":
	default:
		return fmt.Errorf("host %q is not loopback (127.0.0.1 or localhost)", host)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("port %q is not in 1..65535", port)
	}
	return nil
}
