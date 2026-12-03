package support

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
)

func TestTeeHandlerSerializesErrorAttrAsString(t *testing.T) {
	hub := NewLogHub(slog.LevelInfo, 10)
	base := slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: hub.LevelVar()})
	logger := slog.New(NewTeeHandler(base, hub))

	logger.Warn("proxy blocked", "error", errors.New("outbound request blocked by Anti-SSRF policy: restricted IP 10.227.5.52"))

	entries := hub.Recent(5)
	if len(entries) != 1 {
		t.Fatalf("expected 1 log entry, got %d", len(entries))
	}
	raw, err := json.Marshal(entries[0])
	if err != nil {
		t.Fatalf("marshal log entry: %v", err)
	}
	if !strings.Contains(string(raw), "10.227.5.52") {
		t.Fatalf("expected serialized JSON log to contain error text, got: %s", string(raw))
	}
}
