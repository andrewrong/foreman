package waits

import (
	"context"
	tm "time"
)

func prod(ctx context.Context) {
	tm.Sleep(1)      // want `time\.Sleep waits on the real clock`
	<-tm.After(1)    // want `time\.After waits on the real clock`
	_ = tm.Now()     // want `time\.Now reads the real clock`
	f := tm.NewTimer // want `time\.NewTimer waits on the real clock`
	_ = f
	context.WithTimeout(ctx, 1)  // want `context\.WithTimeout waits on the real clock`
	_ = tm.Now().After(tm.Now()) // want `time\.Now reads the real clock` `time\.Now reads the real clock`
	tm.Sleep(1)                  // real-clock: an OS-level backoff the fake clock cannot drive
}
