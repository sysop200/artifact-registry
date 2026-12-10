package scheduler

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"artifact-registry/internal/events"

	"github.com/google/uuid"
)

func TestExecuteAsyncPanicRecovery(t *testing.T) {
	bus := events.NewBus()
	statusCh := make(chan string, 4)
	bus.Subscribe("task.status", func(ev events.Event) {
		if m, ok := ev.Payload.(map[string]any); ok {
			if st, ok := m["status"].(string); ok {
				statusCh <- st
			}
		}
	})

	sched := New(nil, bus, t.TempDir(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	task := &Task{
		ID:   uuid.New(),
		Name: "panic-test",
		Type: "test.panic",
	}
	execID := uuid.New()
	logPath := t.TempDir() + "/task.log"

	ctx, cancel := context.WithCancel(context.Background())
	sched.mu.Lock()
	sched.cancels[task.ID] = cancel
	sched.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		sched.executeAsync(ctx, cancel, task, execID, logPath, func(context.Context, map[string]any, func(string, ...any)) (string, error) {
			panic("boom in task")
		})
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("executeAsync did not finish after panic")
	}

	select {
	case st := <-statusCh:
		if st != "failed" {
			t.Fatalf("expected task status 'failed' after panic, got %q", st)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("expected task.status failed event after task panic")
	}

	sched.mu.Lock()
	_, stillRegistered := sched.cancels[task.ID]
	sched.mu.Unlock()
	if stillRegistered {
		t.Fatal("expected task cancel func to be cleaned up after panic")
	}
}
