package events

import (
	"encoding/json"
	"sync"
	"time"
)

// Event — доменное событие системы, доставляемое внутренним подписчикам и по SSE в Web UI.
type Event struct {
	Type      string    `json:"type"`
	Payload   any       `json:"payload,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// Handler — обработчик событий внутри Go-процесса.
type Handler func(Event)

// Bus объединяет внутреннюю шину событий и потокобезопасный SSE Hub.
type Bus struct {
	mu       sync.RWMutex
	handlers map[string][]Handler
	sseSubs  map[chan []byte]struct{}
}

func NewBus() *Bus {
	return &Bus{
		handlers: make(map[string][]Handler),
		sseSubs:  make(map[chan []byte]struct{}),
	}
}

// Subscribe регистрирует внутренний обработчик на указанный тип события (или "*" для всех).
func (b *Bus) Subscribe(eventType string, h Handler) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.handlers[eventType] = append(b.handlers[eventType], h)
}

const maxSSESubscribers = 200

// SubscribeSSE открывает буферизированный канал для SSE-клиента (возвращает nil при превышении лимита подписчиков).
func (b *Bus) SubscribeSSE() chan []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.sseSubs) >= maxSSESubscribers {
		return nil
	}
	ch := make(chan []byte, 32)
	b.sseSubs[ch] = struct{}{}
	return ch
}

// UnsubscribeSSE закрывает и удаляет канал SSE-клиента.
func (b *Bus) UnsubscribeSSE(ch chan []byte) {
	b.mu.Lock()
	if _, ok := b.sseSubs[ch]; ok {
		delete(b.sseSubs, ch)
		close(ch)
	}
	b.mu.Unlock()
}

// Publish публикует событие всем локальным подписчикам и подключённым SSE-клиентам без блокировок.
func (b *Bus) Publish(eventType string, payload any) {
	ev := Event{
		Type:      eventType,
		Payload:   payload,
		Timestamp: time.Now().UTC(),
	}
	raw, _ := json.Marshal(ev)

	b.mu.RLock()
	local := make([]Handler, 0, len(b.handlers[eventType])+len(b.handlers["*"]))
	local = append(local, b.handlers[eventType]...)
	local = append(local, b.handlers["*"]...)
	for ch := range b.sseSubs {
		select {
		case ch <- raw:
		default:
			// Пропускаем событие для медленного SSE-клиента, чтобы не блокировать ядро
		}
	}
	b.mu.RUnlock()

	for _, h := range local {
		go h(ev)
	}
}

// Close закрывает все активные SSE-подписки при остановке сервера.
func (b *Bus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.sseSubs {
		delete(b.sseSubs, ch)
		close(ch)
	}
}
