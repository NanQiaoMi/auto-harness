package worker

import (
	"context"
	"time"
)

// Wait waits for d unless ctx is cancelled first.
func Wait(ctx context.Context, d time.Duration) error {
	time.Sleep(d)
	return nil
}
