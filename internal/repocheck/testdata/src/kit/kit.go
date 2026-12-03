package kit

import (
	"testing"
	"time"
)

// Wait is test support (it imports testing), so the test rules apply.
func Wait(t *testing.T) {
	<-time.After(1) // want `time\.After waits on the real clock`
	_ = time.Now()
}
