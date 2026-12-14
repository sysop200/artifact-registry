package app

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// Phase описывает упорядоченный этап жизненного цикла приложения.
type Phase int

const (
	PhaseOff Phase = iota
	PhaseConfig
	PhaseDatabase
	PhaseCrypto
	PhaseBlobStores
	PhaseEventBus
	PhaseSecurity
	PhaseRepositories
	PhaseScheduler
	PhaseHTTP
)

func (p Phase) String() string {
	switch p {
	case PhaseOff:
		return "OFF"
	case PhaseConfig:
		return "CONFIG"
	case PhaseDatabase:
		return "DATABASE"
	case PhaseCrypto:
		return "CRYPTO"
	case PhaseBlobStores:
		return "BLOBSTORES"
	case PhaseEventBus:
		return "EVENTBUS"
	case PhaseSecurity:
		return "SECURITY"
	case PhaseRepositories:
		return "REPOSITORIES"
	case PhaseScheduler:
		return "SCHEDULER"
	case PhaseHTTP:
		return "HTTP"
	default:
		return "UNKNOWN"
	}
}

// Component — управляемый компонент жизненного цикла.
type Component struct {
	Name  string
	Phase Phase
	Start func(ctx context.Context) error
	Stop  func(ctx context.Context) error
}

// LifecycleManager запускает компоненты строго по фазам и останавливает их в обратном порядке.
type LifecycleManager struct {
	mu              sync.RWMutex
	logger          *slog.Logger
	rollbackTimeout time.Duration
	components      []Component
	started         []Component
	currentPhase    Phase
	ready           bool
}

func NewLifecycleManager(logger *slog.Logger) *LifecycleManager {
	return &LifecycleManager{
		logger:          logger,
		rollbackTimeout: 30 * time.Second,
		currentPhase:    PhaseOff,
	}
}

// SetRollbackTimeout задаёт таймаут отката запущенных компонентов при ошибке старта.
func (m *LifecycleManager) SetRollbackTimeout(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d > 0 {
		m.rollbackTimeout = d
	}
}

func (m *LifecycleManager) Register(c Component) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.components = append(m.components, c)
}

func (m *LifecycleManager) CurrentPhase() Phase {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.currentPhase
}

func (m *LifecycleManager) IsReady() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.ready
}

// StartAll запускает зарегистрированные компоненты в порядке фаз (PhaseConfig -> PhaseHTTP).
func (m *LifecycleManager) StartAll(ctx context.Context) error {
	for phase := PhaseConfig; phase <= PhaseHTTP; phase++ {
		m.mu.Lock()
		var batch []Component
		for _, c := range m.components {
			if c.Phase == phase {
				batch = append(batch, c)
			}
		}
		m.mu.Unlock()

		for _, c := range batch {
			m.logger.Info("starting component", "phase", phase.String(), "component", c.Name)
			if c.Start != nil {
				if err := c.Start(ctx); err != nil {
					m.logger.Error("component failed to start", "phase", phase.String(), "component", c.Name, "error", err)
					m.mu.RLock()
					timeout := m.rollbackTimeout
					m.mu.RUnlock()
					if timeout <= 0 {
						timeout = 30 * time.Second
					}
					stopCtx, cancel := context.WithTimeout(context.Background(), timeout)
					_ = m.StopAll(stopCtx)
					cancel()
					return fmt.Errorf("start component %s (phase %s): %w", c.Name, phase.String(), err)
				}
			}
			m.mu.Lock()
			m.started = append(m.started, c)
			m.currentPhase = phase
			m.mu.Unlock()
		}
	}

	m.mu.Lock()
	m.ready = true
	m.mu.Unlock()
	m.logger.Info("application lifecycle ready", "phase", m.CurrentPhase().String())
	return nil
}

// StopAll корректно останавливает запущенные компоненты в строго обратном порядке.
func (m *LifecycleManager) StopAll(ctx context.Context) error {
	m.mu.Lock()
	m.ready = false
	toStop := make([]Component, len(m.started))
	copy(toStop, m.started)
	m.started = nil
	m.mu.Unlock()

	var firstErr error
	for i := len(toStop) - 1; i >= 0; i-- {
		c := toStop[i]
		if c.Stop == nil {
			continue
		}
		m.logger.Info("stopping component", "phase", c.Phase.String(), "component", c.Name)
		if err := c.Stop(ctx); err != nil {
			m.logger.Error("component stop error", "component", c.Name, "error", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}

	m.mu.Lock()
	m.currentPhase = PhaseOff
	m.mu.Unlock()
	return firstErr
}
