package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"artifact-registry/internal/database"
	"artifact-registry/internal/events"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/robfig/cron/v3"
)

var (
	ErrTaskNotFound     = errors.New("задача планировщика не найдена")
	ErrUnknownTaskType  = errors.New("неизвестный тип задачи")
	ErrInvalidSchedule  = errors.New("некорректное расписание задачи")
	ErrTaskAlreadyRuns  = errors.New("задача уже выполняется")
	ErrTaskDisabled     = errors.New("задача отключена (enabled=false)")
	ErrAdvisoryLockBusy = errors.New("не удалось получить выделенное соединение БД для advisory lock")
)

// Task — модель задачи в таблице scheduled_tasks.
type Task struct {
	ID           uuid.UUID      `json:"id"`
	Name         string         `json:"name"`
	Type         string         `json:"type"`
	Enabled      bool           `json:"enabled"`
	ScheduleType string         `json:"schedule_type"` // manual | once | interval | cron
	ScheduleExpr string         `json:"schedule_expr"`
	Properties   map[string]any `json:"properties"`
	LastRunAt    *time.Time     `json:"last_run_at,omitempty"`
	LastStatus   string         `json:"last_status"`
	NextRunAt    *time.Time     `json:"next_run_at,omitempty"`
	Running      bool           `json:"running"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

// Execution — запись запуска задачи в task_executions.
type Execution struct {
	ID         uuid.UUID  `json:"id"`
	TaskID     uuid.UUID  `json:"task_id"`
	Status     string     `json:"status"` // running | succeeded | failed | cancelled
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Message    string     `json:"message"`
	LogPath    string     `json:"log_path"`
}

// TaskTypeInfo описывает доступный тип встроенной задачи для UI.
type TaskTypeInfo struct {
	Type        string `json:"type"`
	DisplayName string `json:"display_name"`
	Description string `json:"description"`
}

// TaskHandler выполняет полезную работу задачи, записывая лог через logf.
type TaskHandler func(ctx context.Context, props map[string]any, logf func(string, ...any)) (string, error)

// Scheduler управляет расписанием (robfig/cron/v3), PostgreSQL advisory locks, историей и live-логами задач.
type Scheduler struct {
	db      *database.DB
	bus     *events.Bus
	dataDir string
	logger  *slog.Logger

	cron     *cron.Cron
	mu       sync.Mutex
	handlers map[string]TaskHandler
	typeInfo map[string]TaskTypeInfo
	entries  map[uuid.UUID]cron.EntryID
	timers   map[uuid.UUID]*time.Timer
	cancels  map[uuid.UUID]context.CancelFunc
	started   bool
	heavySem  chan struct{}
	mirrorSem chan struct{}
}

func New(db *database.DB, bus *events.Bus, dataDir string, logger *slog.Logger) *Scheduler {
	return &Scheduler{
		db:        db,
		bus:       bus,
		dataDir:   dataDir,
		logger:    logger,
		cron:      cron.New(),
		handlers:  make(map[string]TaskHandler),
		typeInfo:  make(map[string]TaskTypeInfo),
		entries:   make(map[uuid.UUID]cron.EntryID),
		timers:    make(map[uuid.UUID]*time.Timer),
		cancels:   make(map[uuid.UUID]context.CancelFunc),
		heavySem:  make(chan struct{}, 2),
		mirrorSem: make(chan struct{}, 1),
	}
}

func (s *Scheduler) RegisterTaskType(info TaskTypeInfo, h TaskHandler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[info.Type] = h
	s.typeInfo[info.Type] = info
}

func (s *Scheduler) ListTaskTypes() []TaskTypeInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]TaskTypeInfo, 0, len(s.typeInfo))
	for _, info := range s.typeInfo {
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Type < out[j].Type })
	return out
}

func (s *Scheduler) Start(ctx context.Context) error {
	_ = os.MkdirAll(filepath.Join(s.dataDir, "logs", "tasks"), 0o750)
	tasks, err := s.List(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	for i := range tasks {
		t := tasks[i]
		if t.Enabled {
			s.scheduleLocked(&t)
		}
	}
	s.cron.Start()
	s.started = true
	s.mu.Unlock()
	s.logger.Info("task scheduler started", "tasks", len(tasks))
	return nil
}

func (s *Scheduler) Stop(ctx context.Context) error {
	s.mu.Lock()
	for id, tm := range s.timers {
		if tm != nil {
			tm.Stop()
		}
		delete(s.timers, id)
	}
	for _, cancel := range s.cancels {
		cancel()
	}
	started := s.started
	s.started = false
	s.mu.Unlock()

	if started {
		stopCtx := s.cron.Stop()
		select {
		case <-stopCtx.Done():
		case <-ctx.Done():
		}
	}
	return nil
}

func validateSchedule(schedType, expr string) (string, error) {
	schedType = strings.ToLower(strings.TrimSpace(schedType))
	expr = strings.TrimSpace(expr)
	switch schedType {
	case "manual":
		return "", nil
	case "once":
		if expr != "" {
			if _, err := time.Parse(time.RFC3339, expr); err != nil {
				return "", fmt.Errorf("%w: для once ожидается RFC3339 дата/время", ErrInvalidSchedule)
			}
		}
		return expr, nil
	case "interval":
		if expr == "" {
			return "", fmt.Errorf("%w: для interval требуется длительность (например 1h, 30m)", ErrInvalidSchedule)
		}
		d, err := time.ParseDuration(expr)
		if err != nil || d < time.Second {
			return "", fmt.Errorf("%w: некорректный интервал %q", ErrInvalidSchedule, expr)
		}
		return "@every " + d.String(), nil
	case "cron":
		parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
		if _, err := parser.Parse(expr); err != nil {
			return "", fmt.Errorf("%w: %v", ErrInvalidSchedule, err)
		}
		return expr, nil
	default:
		return "", fmt.Errorf("%w: неизвестный тип расписания %q", ErrInvalidSchedule, schedType)
	}
}

func (s *Scheduler) scheduleLocked(t *Task) {
	if oldID, ok := s.entries[t.ID]; ok {
		s.cron.Remove(oldID)
		delete(s.entries, t.ID)
	}
	if oldTimer, ok := s.timers[t.ID]; ok {
		if oldTimer != nil {
			oldTimer.Stop()
		}
		delete(s.timers, t.ID)
	}
	if !t.Enabled || t.ScheduleType == "manual" {
		return
	}
	if t.ScheduleType == "once" {
		if t.ScheduleExpr == "" {
			return
		}
		when, err := time.Parse(time.RFC3339, t.ScheduleExpr)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("skipping once task with invalid schedule_expr", "task_id", t.ID, "name", t.Name, "schedule_expr", t.ScheduleExpr, "error", err)
			}
			return
		}
		delay := time.Until(when)
		if delay <= 0 {
			if s.logger != nil {
				s.logger.Warn("skipping past-due once task", "task_id", t.ID, "name", t.Name, "schedule_expr", t.ScheduleExpr)
			}
			return
		}
		tid := t.ID
		var timer *time.Timer
		timer = time.AfterFunc(delay, func() {
			s.mu.Lock()
			active := s.timers[tid] == timer
			if active {
				delete(s.timers, tid)
			}
			s.mu.Unlock()
			if active {
				_, _ = s.RunNow(context.Background(), tid)
			}
		})
		s.timers[tid] = timer
		return
	}
	spec, err := validateSchedule(t.ScheduleType, t.ScheduleExpr)
	if err != nil || spec == "" {
		return
	}
	tid := t.ID
	entryID, err := s.cron.AddFunc(spec, func() {
		_, _ = s.RunNow(context.Background(), tid)
	})
	if err == nil {
		s.entries[t.ID] = entryID
	}
}

func (s *Scheduler) List(ctx context.Context) ([]Task, error) {
	rows, err := s.db.Pool.Query(ctx, `
		SELECT id, name, type, enabled, schedule_type, schedule_expr, properties,
		       last_run_at, last_status, next_run_at, created_at, updated_at
		FROM scheduled_tasks
		ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	s.mu.Lock()
	runningSet := make(map[uuid.UUID]bool, len(s.cancels))
	for id := range s.cancels {
		runningSet[id] = true
	}
	nextByID := make(map[uuid.UUID]time.Time, len(s.entries))
	for id, eid := range s.entries {
		if e := s.cron.Entry(eid); !e.Next.IsZero() {
			nextByID[id] = e.Next.UTC()
		}
	}
	s.mu.Unlock()

	var out []Task
	for rows.Next() {
		var (
			t   Task
			raw []byte
		)
		if err := rows.Scan(
			&t.ID, &t.Name, &t.Type, &t.Enabled, &t.ScheduleType, &t.ScheduleExpr,
			&raw, &t.LastRunAt, &t.LastStatus, &t.NextRunAt, &t.CreatedAt, &t.UpdatedAt,
		); err != nil {
			return nil, err
		}
		t.Properties = map[string]any{}
		_ = json.Unmarshal(raw, &t.Properties)
		t.Running = runningSet[t.ID]
		if nxt, ok := nextByID[t.ID]; ok {
			t.NextRunAt = &nxt
		}
		out = append(out, t)
	}
	if out == nil {
		out = []Task{}
	}
	return out, rows.Err()
}

func (s *Scheduler) Get(ctx context.Context, id uuid.UUID) (*Task, error) {
	var (
		t   Task
		raw []byte
	)
	err := s.db.Pool.QueryRow(ctx, `
		SELECT id, name, type, enabled, schedule_type, schedule_expr, properties,
		       last_run_at, last_status, next_run_at, created_at, updated_at
		FROM scheduled_tasks WHERE id = $1
	`, id).Scan(
		&t.ID, &t.Name, &t.Type, &t.Enabled, &t.ScheduleType, &t.ScheduleExpr,
		&raw, &t.LastRunAt, &t.LastStatus, &t.NextRunAt, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTaskNotFound
		}
		return nil, err
	}
	t.Properties = map[string]any{}
	_ = json.Unmarshal(raw, &t.Properties)
	s.mu.Lock()
	_, t.Running = s.cancels[t.ID]
	s.mu.Unlock()
	return &t, nil
}

func (s *Scheduler) Create(ctx context.Context, name, taskType string, enabled bool, schedType, schedExpr string, props map[string]any) (*Task, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	_, ok := s.handlers[taskType]
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownTaskType, taskType)
	}
	if _, err := validateSchedule(schedType, schedExpr); err != nil {
		return nil, err
	}
	if props == nil {
		props = map[string]any{}
	}
	pJSON, _ := json.Marshal(props)

	var t Task
	var outRaw []byte
	err := s.db.Pool.QueryRow(ctx, `
		INSERT INTO scheduled_tasks (name, type, enabled, schedule_type, schedule_expr, properties, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, NOW(), NOW())
		RETURNING id, name, type, enabled, schedule_type, schedule_expr, properties, last_run_at, last_status, next_run_at, created_at, updated_at
	`, strings.TrimSpace(name), taskType, enabled, strings.ToLower(schedType), strings.TrimSpace(schedExpr), pJSON).Scan(
		&t.ID, &t.Name, &t.Type, &t.Enabled, &t.ScheduleType, &t.ScheduleExpr,
		&outRaw, &t.LastRunAt, &t.LastStatus, &t.NextRunAt, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	t.Properties = map[string]any{}
	_ = json.Unmarshal(outRaw, &t.Properties)

	s.mu.Lock()
	s.scheduleLocked(&t)
	s.mu.Unlock()
	return &t, nil
}

func (s *Scheduler) Update(ctx context.Context, id uuid.UUID, name, taskType string, enabled bool, schedType, schedExpr string, props map[string]any) (*Task, error) {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("%w: не указано название задачи", ErrInvalidSchedule)
	}
	taskType = strings.TrimSpace(taskType)
	if taskType != "" {
		s.mu.Lock()
		_, ok := s.handlers[taskType]
		s.mu.Unlock()
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrUnknownTaskType, taskType)
		}
	}
	if _, err := validateSchedule(schedType, schedExpr); err != nil {
		return nil, err
	}
	if props == nil {
		props = map[string]any{}
	}
	pJSON, _ := json.Marshal(props)

	var t Task
	var outRaw []byte
	err := s.db.Pool.QueryRow(ctx, `
		UPDATE scheduled_tasks
		SET name = $2,
		    type = COALESCE(NULLIF($3, ''), type),
		    enabled = $4,
		    schedule_type = $5,
		    schedule_expr = $6,
		    properties = $7,
		    next_run_at = NULL,
		    updated_at = NOW()
		WHERE id = $1
		RETURNING id, name, type, enabled, schedule_type, schedule_expr, properties, last_run_at, last_status, next_run_at, created_at, updated_at
	`, id, name, taskType, enabled, strings.ToLower(strings.TrimSpace(schedType)), strings.TrimSpace(schedExpr), pJSON).Scan(
		&t.ID, &t.Name, &t.Type, &t.Enabled, &t.ScheduleType, &t.ScheduleExpr,
		&outRaw, &t.LastRunAt, &t.LastStatus, &t.NextRunAt, &t.CreatedAt, &t.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTaskNotFound
		}
		return nil, err
	}
	t.Properties = map[string]any{}
	_ = json.Unmarshal(outRaw, &t.Properties)

	s.mu.Lock()
	s.scheduleLocked(&t)
	_, t.Running = s.cancels[t.ID]
	if eid, ok := s.entries[t.ID]; ok {
		if e := s.cron.Entry(eid); !e.Next.IsZero() {
			nxt := e.Next.UTC()
			t.NextRunAt = &nxt
		}
	}
	s.mu.Unlock()
	return &t, nil
}

func (s *Scheduler) Delete(ctx context.Context, id uuid.UUID) error {
	if err := s.db.Freeze.CheckWritable(); err != nil {
		return err
	}
	s.StopTask(id)
	s.mu.Lock()
	if eid, ok := s.entries[id]; ok {
		s.cron.Remove(eid)
		delete(s.entries, id)
	}
	if tm, ok := s.timers[id]; ok {
		if tm != nil {
			tm.Stop()
		}
		delete(s.timers, id)
	}
	s.mu.Unlock()

	tag, err := s.db.Pool.Exec(ctx, `DELETE FROM scheduled_tasks WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTaskNotFound
	}
	return nil
}

func advisoryLockKey(id uuid.UUID) int64 {
	h := fnv.New64a()
	_, _ = h.Write(id[:])
	return int64(h.Sum64())
}

// RunNow запускает задачу немедленно в отдельной горутине с защитой PostgreSQL advisory lock.
func (s *Scheduler) RunNow(ctx context.Context, id uuid.UUID) (*Execution, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !t.Enabled {
		return nil, ErrTaskDisabled
	}
	s.mu.Lock()
	h, ok := s.handlers[t.Type]
	if !ok {
		s.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrUnknownTaskType, t.Type)
	}
	if _, already := s.cancels[t.ID]; already {
		s.mu.Unlock()
		return nil, ErrTaskAlreadyRuns
	}
	runCtx, cancel := context.WithCancel(context.Background())
	s.cancels[t.ID] = cancel
	s.mu.Unlock()

	execID := uuid.New()
	logDir := filepath.Join(s.dataDir, "logs", "tasks")
	_ = os.MkdirAll(logDir, 0o750)
	logPath := filepath.Join(logDir, execID.String()+".log")

	var execRec Execution
	err = s.db.Pool.QueryRow(ctx, `
		INSERT INTO task_executions (id, task_id, status, started_at, message, log_path)
		VALUES ($1, $2, 'running', NOW(), 'Выполняется...', $3)
		RETURNING id, task_id, status, started_at, message, log_path
	`, execID, t.ID, logPath).Scan(&execRec.ID, &execRec.TaskID, &execRec.Status, &execRec.StartedAt, &execRec.Message, &execRec.LogPath)
	if err != nil {
		s.mu.Lock()
		delete(s.cancels, t.ID)
		s.mu.Unlock()
		cancel()
		return nil, err
	}

	if s.bus != nil {
		s.bus.Publish("task.status", map[string]any{"task_id": t.ID, "execution_id": execID, "status": "running", "name": t.Name})
	}

	go s.executeAsync(runCtx, cancel, t, execID, logPath, h)
	return &execRec, nil
}

func (s *Scheduler) executeAsync(runCtx context.Context, cancel context.CancelFunc, t *Task, execID uuid.UUID, logPath string, h TaskHandler) {
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.cancels, t.ID)
		s.mu.Unlock()
	}()

	logFile, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if logFile != nil {
		defer func() { _ = logFile.Close() }()
	}

	logf := func(format string, args ...any) {
		line := fmt.Sprintf("[%s] %s", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
		if logFile != nil {
			_, _ = fmt.Fprintln(logFile, line)
		}
		if s.bus != nil {
			s.bus.Publish("task.log", map[string]any{"task_id": t.ID, "execution_id": execID, "line": line})
		}
	}

	finished := false
	defer func() {
		if r := recover(); r != nil {
			stack := debug.Stack()
			logf("КРИТИЧЕСКАЯ ОШИБКА (panic): %v\n%s", r, string(stack))
			if s.logger != nil {
				s.logger.Error("scheduler task panicked",
					"task_id", t.ID,
					"task_name", t.Name,
					"task_type", t.Type,
					"execution_id", execID,
					"panic", r,
					"stack", string(stack),
				)
			}
			if !finished {
				s.finishExecution(t.ID, execID, "failed", fmt.Sprintf("panic: %v", r))
				finished = true
			}
		}
	}()

	// Ограничиваем параллельность тяжёлых задач (mirror-sync отдельно, остальные — общий heavySem)
	sem := s.heavySem
	if t.Type == "repository.mirror-sync" {
		sem = s.mirrorSem
	}
	if sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			logf("ожидание свободного слота выполнения...")
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-runCtx.Done():
				s.finishExecution(t.ID, execID, "cancelled", "отменена в очереди ожидания")
				finished = true
				return
			}
		}
	}

	// Берём PostgreSQL advisory lock на выделенном соединении вне основного пула запросов.
	// При сбое подключения делаем несколько попыток и завершаем задачу ошибкой (никогда не выполняем без блокировки).
	if s.db != nil && s.db.Pool != nil {
		var (
			lockConn *pgx.Conn
			connErr  error
		)
		poolCfg := s.db.Pool.Config()
		if poolCfg != nil && poolCfg.ConnConfig != nil {
			for attempt := 0; attempt < 3; attempt++ {
				if attempt > 0 {
					timer := time.NewTimer(time.Duration(attempt) * 300 * time.Millisecond)
					select {
					case <-runCtx.Done():
						timer.Stop()
						s.finishExecution(t.ID, execID, "cancelled", "отменена при получении advisory lock")
						finished = true
						return
					case <-timer.C:
					}
				}
				dialCtx, dialCancel := context.WithTimeout(runCtx, 5*time.Second)
				lockConn, connErr = pgx.ConnectConfig(dialCtx, poolCfg.ConnConfig.Copy())
				dialCancel()
				if connErr == nil {
					break
				}
			}
		} else {
			connErr = ErrAdvisoryLockBusy
		}
		if connErr != nil {
			logf("ошибка получения выделенного соединения БД для advisory lock: %v", connErr)
			if s.logger != nil {
				s.logger.Error("scheduler failed to open dedicated advisory lock connection",
					"task_id", t.ID,
					"task_name", t.Name,
					"error", connErr,
				)
			}
			s.finishExecution(t.ID, execID, "failed", fmt.Sprintf("не удалось получить advisory lock: %v", connErr))
			finished = true
			return
		}
		lockKey := advisoryLockKey(t.ID)
		var locked bool
		lockQueryCtx, lockQueryCancel := context.WithTimeout(runCtx, 5*time.Second)
		lockErr := lockConn.QueryRow(lockQueryCtx, `SELECT pg_try_advisory_lock($1)`, lockKey).Scan(&locked)
		lockQueryCancel()
		if lockErr != nil {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = lockConn.Close(closeCtx)
			closeCancel()
			logf("ошибка проверки advisory lock: %v", lockErr)
			if s.logger != nil {
				s.logger.Error("scheduler failed to query advisory lock",
					"task_id", t.ID,
					"task_name", t.Name,
					"error", lockErr,
				)
			}
			s.finishExecution(t.ID, execID, "failed", fmt.Sprintf("ошибка advisory lock: %v", lockErr))
			finished = true
			return
		}
		defer func() {
			unlockCtx, unlockCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer unlockCancel()
			_, _ = lockConn.Exec(unlockCtx, `SELECT pg_advisory_unlock($1)`, lockKey)
			_ = lockConn.Close(unlockCtx)
		}()
		if !locked {
			logf("задача пропущена: удерживается advisory lock другим процессом")
			s.finishExecution(t.ID, execID, "cancelled", "удерживается блокировка другим экземпляром")
			finished = true
			return
		}
	}

	logf("запуск задачи %q (тип: %s)", t.Name, t.Type)
	msg, runErr := h(runCtx, t.Properties, logf)

	status := "succeeded"
	if runErr != nil {
		if errors.Is(runErr, context.Canceled) || runCtx.Err() != nil {
			status = "cancelled"
			msg = "отменена пользователем"
		} else {
			status = "failed"
			msg = runErr.Error()
		}
		logf("завершено со статусом %s: %s", status, msg)
	} else {
		if msg == "" {
			msg = "успешно выполнено"
		}
		logf("успешно завершено: %s", msg)
	}

	s.finishExecution(t.ID, execID, status, msg)
	finished = true
}

func (s *Scheduler) finishExecution(taskID, execID uuid.UUID, status, msg string) {
	if s.db != nil && s.db.Pool != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = s.db.Pool.Exec(ctx, `
			UPDATE task_executions SET status = $2, finished_at = NOW(), message = $3 WHERE id = $1
		`, execID, status, msg)
		_, _ = s.db.Pool.Exec(ctx, `
			UPDATE scheduled_tasks SET last_run_at = NOW(), last_status = $2, updated_at = NOW() WHERE id = $1
		`, taskID, status)
	}
	if s.bus != nil {
		s.bus.Publish("task.status", map[string]any{"task_id": taskID, "execution_id": execID, "status": status, "message": msg})
	}
}

// StopTask отменяет текущее выполнение задачи через context.CancelFunc.
func (s *Scheduler) StopTask(id uuid.UUID) bool {
	s.mu.Lock()
	cancel, ok := s.cancels[id]
	s.mu.Unlock()
	if ok {
		cancel()
	}
	return ok
}

func (s *Scheduler) ListExecutions(ctx context.Context, taskID uuid.UUID, limit int) ([]Execution, error) {
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	rows, err := s.db.Pool.Query(ctx, `
		SELECT id, task_id, status, started_at, finished_at, message, log_path
		FROM task_executions
		WHERE task_id = $1
		ORDER BY started_at DESC
		LIMIT $2
	`, taskID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Execution
	for rows.Next() {
		var e Execution
		if err := rows.Scan(&e.ID, &e.TaskID, &e.Status, &e.StartedAt, &e.FinishedAt, &e.Message, &e.LogPath); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if out == nil {
		out = []Execution{}
	}
	return out, rows.Err()
}

func (s *Scheduler) ReadLatestLog(ctx context.Context, taskID uuid.UUID) (string, error) {
	var logPath string
	err := s.db.Pool.QueryRow(ctx, `
		SELECT log_path FROM task_executions WHERE task_id = $1 ORDER BY started_at DESC LIMIT 1
	`, taskID).Scan(&logPath)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	if logPath == "" {
		return "", nil
	}
	raw, err := os.ReadFile(logPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", err
	}
	return string(raw), nil
}
