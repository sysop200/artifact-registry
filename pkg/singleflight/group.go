package singleflight

import "sync"

type call[T any] struct {
	wg  sync.WaitGroup
	val T
	err error
}

// Group предотвращает дублирование одновременных дорогостоящих операций (например, скачивание из апстрима) по одному ключу.
type Group[T any] struct {
	mu    sync.Mutex
	calls map[string]*call[T]
}

// NewGroup инициализирует группу дедупликации запросов.
func NewGroup[T any]() *Group[T] {
	return &Group[T]{
		calls: make(map[string]*call[T]),
	}
}

// Do выполняет функцию fn только один раз для всех одновременных вызовов с одинаковым key.
func (g *Group[T]) Do(key string, fn func() (T, error)) (T, error) {
	g.mu.Lock()
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		return c.val, c.err
	}

	c := new(call[T])
	c.wg.Add(1)
	g.calls[key] = c
	g.mu.Unlock()

	c.val, c.err = fn()
	c.wg.Done()

	g.mu.Lock()
	delete(g.calls, key)
	g.mu.Unlock()

	return c.val, c.err
}
