package reap

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("FM_TEST_BLOCK") == "1" {
		// A session-like child: not an Apple platform binary, so `ps -E` can
		// show its environment (it cannot for /bin/cat and friends).
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
	if os.Getenv("FM_TEST_BLOCK") == "hold" {
		// Says who it is, then lives until SIGUSR1 (a stand-in for a runaway
		// `yes`): the test ends it cleanly to prove it survived.
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGUSR1)
		fmt.Println("hold", os.Getpid())
		<-c
		os.Exit(0)
	}
	if os.Getenv("FM_TEST_BLOCK") == "ignoreterm" {
		// Same, but it survives SIGTERM (saying so on stdout), like a daemon
		// that ignores the polite request.
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGTERM)
		fmt.Println("ready")
		for range c {
			fmt.Println("ignored")
		}
	}
	os.Exit(m.Run())
}
