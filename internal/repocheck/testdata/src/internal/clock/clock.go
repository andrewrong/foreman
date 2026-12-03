package clock

import (
	"context"
	"time"
)

// The clock package is the one place that may touch the real clock.
func Real(ctx context.Context) {
	<-time.After(1)
	_ = time.Now()
	context.WithTimeout(ctx, 1)
}
