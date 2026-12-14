package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestLifecycleRollbackTimeout(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	lm := NewLifecycleManager(logger)
	lm.SetRollbackTimeout(60 * time.Millisecond)

	var stopCtxErr error
	lm.Register(Component{
		Name:  "hanging-stop",
		Phase: PhaseConfig,
		Stop: func(ctx context.Context) error {
			<-ctx.Done()
			stopCtxErr = ctx.Err()
			return stopCtxErr
		},
	})
	lm.Register(Component{
		Name:  "failing-start",
		Phase: PhaseDatabase,
		Start: func(context.Context) error {
			return errors.New("boom")
		},
	})

	start := time.Now()
	err := lm.StartAll(context.Background())
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected StartAll to fail")
	}
	if !errors.Is(stopCtxErr, context.DeadlineExceeded) {
		t.Fatalf("expected rollback Stop context to expire with DeadlineExceeded, got %v", stopCtxErr)
	}
	if elapsed > time.Second {
		t.Fatalf("rollback took too long: %v", elapsed)
	}
}
