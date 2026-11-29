package worker

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWaitHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := Wait(ctx, 2*time.Second)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait error = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Fatalf("Wait returned after %v, want under 300ms", elapsed)
	}
}

func TestWaitCompletes(t *testing.T) {
	if err := Wait(context.Background(), 10*time.Millisecond); err != nil {
		t.Fatalf("Wait returned %v, want nil", err)
	}
}
