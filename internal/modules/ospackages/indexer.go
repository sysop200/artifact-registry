package ospackages

import (
	"context"
	"log"
	"sync"
	"time"
)

// ReindexFunc описывает функцию пересборки метаданных конкретного репозитория.
type ReindexFunc func(ctx context.Context, repoKey string) error

// DebounceIndexer объединяет частые события загрузки пакетов в один запуск переиндексации.
type DebounceIndexer struct {
	delay   time.Duration
	fn      ReindexFunc
	mu      sync.Mutex
	timers  map[string]*time.Timer
	wg      sync.WaitGroup
	ctx     context.Context
	cancel  context.CancelFunc
	stopped bool
}

// NewDebounceIndexer создает воркер отложенной переиндексации с заданным окном задержки.
func NewDebounceIndexer(delay time.Duration, fn ReindexFunc) *DebounceIndexer {
	ctx, cancel := context.WithCancel(context.Background())
	return &DebounceIndexer{
		delay:  delay,
		fn:     fn,
		timers: make(map[string]*time.Timer),
		ctx:    ctx,
		cancel: cancel,
	}
}

// Schedule планирует переиндексацию репозитория через интервал delay (сбрасывая предыдущий таймер при новых загрузках).
func (idx *DebounceIndexer) Schedule(repoKey string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	if idx.stopped {
		return
	}

	if existing, ok := idx.timers[repoKey]; ok {
		existing.Stop()
	}

	idx.timers[repoKey] = time.AfterFunc(idx.delay, func() {
		idx.runJob(repoKey)
	})
}

// FlushNow немедленно отменяет отложенный таймер и выполняет переиндексацию синхронно.
func (idx *DebounceIndexer) FlushNow(ctx context.Context, repoKey string) error {
	idx.mu.Lock()
	if existing, ok := idx.timers[repoKey]; ok {
		existing.Stop()
		delete(idx.timers, repoKey)
	}
	idx.mu.Unlock()

	return idx.fn(ctx, repoKey)
}

func (idx *DebounceIndexer) runJob(repoKey string) {
	idx.mu.Lock()
	if idx.stopped {
		idx.mu.Unlock()
		return
	}
	delete(idx.timers, repoKey)
	idx.wg.Add(1)
	idx.mu.Unlock()

	defer idx.wg.Done()

	jobCtx, cancel := context.WithTimeout(idx.ctx, 2*time.Minute)
	defer cancel()

	if err := idx.fn(jobCtx, repoKey); err != nil {
		log.Printf("[INDEXER] Ошибка переиндексации репозитория %s: %v", repoKey, err)
	}
}

// Close останавливает планировщик и дожидается завершения активных задач индексации.
func (idx *DebounceIndexer) Close() {
	idx.mu.Lock()
	idx.stopped = true
	for k, t := range idx.timers {
		t.Stop()
		delete(idx.timers, k)
	}
	idx.mu.Unlock()

	idx.cancel()
	idx.wg.Wait()
}
