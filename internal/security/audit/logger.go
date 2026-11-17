package audit

import (
	"context"
	"log"
	"time"

	"artifact-registry/internal/domain"

	"github.com/google/uuid"
)

// EventStore описывает контракт сохранения событий аудита в хранилище.
type EventStore interface {
	InsertAuditEvent(ctx context.Context, event *domain.AuditEvent) error
}

// Logger обеспечивает буферизованную асинхронную запись журнала аудита.
type Logger struct {
	store  EventStore
	events chan domain.AuditEvent
	done   chan struct{}
}

// NewLogger запускает фоновый воркер сохранения событий аудита.
func NewLogger(store EventStore, bufferSize int) *Logger {
	l := &Logger{
		store:  store,
		events: make(chan domain.AuditEvent, bufferSize),
		done:   make(chan struct{}),
	}
	go l.worker()
	return l
}

func (l *Logger) worker() {
	defer close(l.done)
	for ev := range l.events {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := l.store.InsertAuditEvent(ctx, &ev); err != nil {
			log.Printf("[AUDIT ERROR] Не удалось записать событие аудита (%s %s): %v", ev.Action, ev.Path, err)
		}
		cancel()
	}
}

// Log помещает событие аудита в очередь на запись.
func (l *Logger) Log(ev domain.AuditEvent) {
	if ev.ID == uuid.Nil {
		ev.ID = uuid.New()
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}

	select {
	case l.events <- ev:
	default:
		log.Printf("[AUDIT WARNING] Очередь событий аудита переполнена, событие отброшено: %s", ev.Path)
	}
}

// Close корректно завершает воркер после записи всех оставшихся в буфере событий.
func (l *Logger) Close() {
	close(l.events)
	<-l.done
}
