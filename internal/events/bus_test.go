package events

import "testing"

func TestBusSSESubscriberCapAndNonBlocking(t *testing.T) {
	b := NewBus()
	defer b.Close()

	subs := make([]chan []byte, 0, maxSSESubscribers)
	for i := 0; i < maxSSESubscribers; i++ {
		ch := b.SubscribeSSE()
		if ch == nil {
			t.Fatalf("subscriber %d unexpectedly rejected", i)
		}
		subs = append(subs, ch)
	}
	if extra := b.SubscribeSSE(); extra != nil {
		t.Fatalf("expected nil channel above maxSSESubscribers=%d", maxSSESubscribers)
	}

	// Медленный подписчик не должен блокировать Publish даже после переполнения буфера (32).
	for i := 0; i < 64; i++ {
		b.Publish("test.event", map[string]int{"i": i})
	}

	b.UnsubscribeSSE(subs[0])
	reused := b.SubscribeSSE()
	if reused == nil {
		t.Fatalf("expected slot to be freed after UnsubscribeSSE")
	}
	b.UnsubscribeSSE(reused)
}
