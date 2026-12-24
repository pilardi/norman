// Package scheduler provides cron-based task scheduling for Norman.
package scheduler

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	v1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	"github.com/norman/norman/pkg/logging"
	"github.com/robfig/cron/v3"
)

// SchedulerTaskState represents the lifecycle state of a scheduled task.
type SchedulerTaskState string

const (
	TaskScheduled SchedulerTaskState = "scheduled"
	TaskRunning   SchedulerTaskState = "running"
	TaskCompleted SchedulerTaskState = "completed"
	TaskFailed    SchedulerTaskState = "failed"
)

// TaskEntry represents a scheduled task to be executed.
type TaskEntry struct {
	ID                string                         `json:"id"`
	Name              string                         `json:"name"`
	Schedule          string                         `json:"schedule"`                     // cron expression (5 or 6 field); empty if deferring by absolute time
	Command           string                         `json:"command"`                      // shell command to execute
	ActivationCommand string                         `json:"activation_command,omitempty"` // optional command to run before task execution (e.g., skill activation)
	OutputHandler     func(result string, err error) `json:"-"`                            // callback for results
	NextRun           time.Time                      `json:"next_run"`
	LastRun           time.Time                      `json:"last_run,omitempty"`
	State             SchedulerTaskState             `json:"state"`
	// DeferUntil is an absolute time at which the task should run (overrides Schedule).
	// If non-zero, NextRun is set to this value and the task runs once.
	DeferUntil time.Time `json:"defer_until,omitempty"`
	// Skill is the associated skill name that should be activated before execution.
	Skill string `json:"skill,omitempty"`
	// ActivationCallback is called before task execution to activate associated skills.
	ActivationCallback func() error `json:"-"`
}

// MarkRunning transitions the task state to running. Returns true if transition succeeded.
func (e *TaskEntry) MarkRunning() bool {
	if e.State == TaskScheduled {
		e.State = TaskRunning
		return true
	}
	return false
}

// MarkCompleted transitions the task state to completed. Returns true if transition succeeded.
// Only valid from TaskRunning — a task that never executed cannot be completed.
func (e *TaskEntry) MarkCompleted() bool {
	if e.State == TaskRunning {
		e.State = TaskCompleted
		return true
	}
	return false
}

// MarkFailed transitions the task state to failed. Returns true if transition succeeded.
// Only valid from TaskRunning — a task that never executed cannot be failed.
func (e *TaskEntry) MarkFailed() bool {
	if e.State == TaskRunning {
		e.State = TaskFailed
		return true
	}
	return false
}

// ResetToScheduled transitions a running task back to scheduled (for cron cycling).
// Only valid from TaskRunning.
func (e *TaskEntry) ResetToScheduled() bool {
	if e.State == TaskRunning {
		e.State = TaskScheduled
		return true
	}
	return false
}

// TaskResult holds the outcome of a task execution.
type TaskResult struct {
	TaskID    string
	Name      string
	Output    string
	Err       error
	Timestamp time.Time
}

// RunCommandFunc is a function type for executing commands.
type RunCommandFunc func(ctx context.Context, provider, workspace string, cmd []string) (*v1.ExecResult, error)

// Scheduler manages registered tasks and dispatches them on schedule.
type Scheduler struct {
	mu         sync.RWMutex
	cron       *cron.Cron
	tasks      map[string]*TaskEntry // ID → entry
	done       chan struct{}
	results    chan TaskResult
	runCommand RunCommandFunc // OpenShell Exec() adapter (nil = fallback to local exec)
}

// NewScheduler creates a new scheduler with the given output channel.
func NewScheduler(results chan TaskResult) *Scheduler {
	return &Scheduler{
		cron:    cron.New(cron.WithSeconds()), // 6-field (second minute hour day month weekday)
		tasks:   make(map[string]*TaskEntry),
		done:    make(chan struct{}),
		results: results,
	}
}

// WithRunCommand wires an OpenShell Exec() adapter into the scheduler.
func (s *Scheduler) WithRunCommand(fn RunCommandFunc) *Scheduler {
	s.runCommand = fn
	return s
}

// WithOutputHandler sets a global callback invoked after each task execution.
func (s *Scheduler) WithOutputHandler(fn func(result string, err error)) *Scheduler {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.tasks {
		entry.OutputHandler = fn
	}
	return s
}

// Defer registers a task to run once at an absolute time.
// The task's NextRun is set to deferUntil; after execution it is marked inactive.
func (s *Scheduler) Defer(entry TaskEntry, deferUntil time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.tasks[entry.ID]; exists {
		return fmt.Errorf("task %q already registered", entry.ID)
	}

	entry.State = TaskScheduled
	entry.NextRun = deferUntil
	entry.DeferUntil = deferUntil

	s.tasks[entry.ID] = &entry
	return nil
}

// Status returns scheduler health metrics: registered task count and last tick time.
func (s *Scheduler) Status() (int, time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	count := len(s.tasks)
	var lastTick time.Time
	for _, entry := range s.tasks {
		if entry.LastRun.After(lastTick) {
			lastTick = entry.LastRun
		}
	}
	return count, lastTick
}

// ToInterfaceSlice converts all registered tasks to []interface{} for persistence.
func (s *Scheduler) ToInterfaceSlice() []interface{} {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]interface{}, 0, len(s.tasks))
	for _, entry := range s.tasks {
		m := map[string]interface{}{
			"id":                 entry.ID,
			"name":               entry.Name,
			"schedule":           entry.Schedule,
			"command":            entry.Command,
			"state":              string(entry.State),
			"activation_command": entry.ActivationCommand,
			"skill":              entry.Skill,
		}
		if !entry.DeferUntil.IsZero() {
			m["defer_until"] = entry.DeferUntil.Format(time.RFC3339)
		}
		result = append(result, m)
	}
	return result
}

// Add registers a new task and starts its schedule.
func (s *Scheduler) Add(entry TaskEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, exists := s.tasks[entry.ID]; exists {
		return fmt.Errorf("task %q already registered", entry.ID)
	}

	entry.State = TaskScheduled
	entry.NextRun = time.Now().Add(1 * time.Minute) // initial next-run estimate

	s.tasks[entry.ID] = &entry
	return nil
}

// Remove unregisters a task and cancels its schedule.
// No state marking — the task is removed from the registry, so state is irrelevant.
func (s *Scheduler) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, ok := s.tasks[id]
	if !ok {
		return fmt.Errorf("task %q not found", id)
	}

	delete(s.tasks, id)
	return nil
}

// Get returns a task by ID.
func (s *Scheduler) Get(id string) (*TaskEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	entry, ok := s.tasks[id]
	if !ok {
		return nil, fmt.Errorf("task %q not found", id)
	}
	return entry, nil
}

// List returns all registered tasks.
func (s *Scheduler) List() []*TaskEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()

	result := make([]*TaskEntry, 0, len(s.tasks))
	for _, entry := range s.tasks {
		result = append(result, entry)
	}
	return result
}

// Start begins the scheduler's background tick loop.
func (s *Scheduler) Start(ctx context.Context) {
	s.cron.Start()
	go s.tickLoop(ctx)
}

// Stop gracefully shuts down the scheduler.
func (s *Scheduler) Stop() {
	close(s.done)
	s.cron.Stop()
}

// tickLoop dispatches tasks on their schedule and pushes results.
func (s *Scheduler) tickLoop(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Collect entries to execute under RLock to avoid holding the lock during task execution
			var entriesToExecute []*TaskEntry
			var isDeferredMap = make(map[string]bool)
			var nextRunMap = make(map[string]time.Time)

			s.mu.RLock()
			now := time.Now()
			for _, entry := range s.tasks {
				if entry.State != TaskScheduled && entry.State != TaskRunning {
					continue
				}
				if now.Before(entry.NextRun) {
					continue
				}

				entry.LastRun = now

				// Deferred tasks run once and are marked inactive after execution.
				isDeferred := !entry.DeferUntil.IsZero() && entry.NextRun.Equal(entry.DeferUntil)

				entriesToExecute = append(entriesToExecute, entry)
				isDeferredMap[entry.ID] = isDeferred
				nextRunMap[entry.ID] = now
			}
			s.mu.RUnlock()

			// Execute tasks outside the lock
			for _, entry := range entriesToExecute {
				// Mark as running before execution; skip if the transition guard fails
				if !entry.MarkRunning() {
					continue
				}

				result := s.executeTask(entry)
				s.results <- result

				// Update state under Lock
				s.mu.Lock()
				if result.Err != nil {
					entry.MarkFailed()
				} else if isDeferredMap[entry.ID] {
					entry.MarkCompleted()
				} else {
					// Cron task: reset back to scheduled after successful execution so it cycles for the next run
					entry.ResetToScheduled()
					entry.NextRun = nextRunMap[entry.ID].Add(1 * time.Minute) // approximate; cron handles precise scheduling
				}
				s.mu.Unlock()
			}
		}
	}
}

// executeTask runs a task's activation callback (skill activation), then activation command, and finally the main command.
func (s *Scheduler) executeTask(entry *TaskEntry) TaskResult {
	start := time.Now()
	output := ""
	var err error

	// 1. Run activation callback (e.g., skill activation via agent loop)
	if entry.ActivationCallback != nil {
		if actErr := entry.ActivationCallback(); actErr != nil {
			logging.Error(context.Background(), "[scheduler] activation callback failed", "task_id", entry.ID, "error", actErr)
		} else {
			logging.Info(context.Background(), "[scheduler] activation callback completed", "task_id", entry.ID, "skill", entry.Skill)
		}
	}

	// 2. Run activation command (e.g., skill activation script)
	if entry.ActivationCommand != "" {
		actOutput, actErr := runCommand([]string{"bash", "-c", entry.ActivationCommand})
		if actErr != nil {
			logging.Error(context.Background(), "[scheduler] activation command failed", "task_id", entry.ID, "error", actErr, "output", actOutput)
		} else {
			logging.Info(context.Background(), "[scheduler] activation command completed", "task_id", entry.ID)
		}
	}

	cmd := []string{"bash", "-c", entry.Command}

	if s.runCommand != nil {
		// Use OpenShell Exec() for workspace execution
		result, execErr := s.runCommand(context.Background(), "default", "", cmd)
		if execErr != nil {
			err = fmt.Errorf("exec: %w", execErr)
		} else {
			output = string(result.Stdout)
			if result.ExitCode != 0 {
				err = fmt.Errorf("exit code %d", result.ExitCode)
			}
		}
	} else {
		// Fallback: local shell exec via os/exec
		resultChan := make(chan string, 1)
		errChan := make(chan error, 1)

		go func() {
			output, err = runCommand(cmd)
			resultChan <- output
			errChan <- err
		}()

		select {
		case out := <-resultChan:
			output = out
		case e := <-errChan:
			if e != nil {
				err = e
			}
		}
	}

	result := TaskResult{
		TaskID:    entry.ID,
		Name:      entry.Name,
		Output:    output,
		Err:       err,
		Timestamp: start,
	}

	// Invoke OutputHandler callback if set.
	if entry.OutputHandler != nil {
		entry.OutputHandler(output, err)
	}

	return result
}

// runCommand executes a shell command locally and returns combined output.
func runCommand(cmd []string) (string, error) {
	cmdStr := strings.Join(cmd, " ")
	out, err := exec.Command("bash", "-c", cmdStr).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("exit code %d: %s", 1, string(out))
	}
	return string(out), nil
}
