package recover

import (
	"context"
	"sync"
)

// CheckDue runs check for each of names that is due now, at most parallel at
// a time, and returns when all have finished (D-364). Projects are independent:
// one whose check fails or is slow never holds another one back. It stops
// starting new checks once ctx is done.
func (o *Onboarding) CheckDue(ctx context.Context, names []string, parallel int, check func(name string)) {
	slots := make(chan struct{}, max(parallel, 1))
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, n := range names {
		if ctx.Err() != nil {
			return
		}
		if !o.Due(n, o.Clock.Now()) {
			continue
		}
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			check(n)
		}()
	}
}
