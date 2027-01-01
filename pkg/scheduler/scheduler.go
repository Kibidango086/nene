// Package scheduler stores Nene's scheduled reminders and fires them while the
// browser page is open. Tasks that became due while Nene was closed are
// reported to the user as missed on the next boot.
package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/nene-agent/nene/pkg/vfs"
)

const statePath = "/var/schedules/state.json"

type Task struct {
	ID        string     `json:"id"`
	Message   string     `json:"message"`
	NextAt    time.Time  `json:"next_at"`
	Repeat    string     `json:"repeat"` // once | daily
	CreatedAt time.Time  `json:"created_at"`
	LastRunAt *time.Time `json:"last_run_at,omitempty"`
}

type stateData struct {
	Tasks []*Task `json:"tasks"`
}

type Scheduler struct {
	fs      *vfs.FS
	emit    func(event string, payload any)
	mu      sync.Mutex
	tasks   []*Task
	nowFunc func() time.Time
	started bool
}

func New(fs *vfs.FS, emit func(string, any)) *Scheduler {
	if emit == nil {
		emit = func(string, any) {}
	}
	s := &Scheduler{fs: fs, emit: emit, nowFunc: time.Now}
	s.loadLocked()
	return s
}

// SetNowFunc overrides the clock for tests.
func (s *Scheduler) SetNowFunc(fn func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nowFunc = fn
}

func (s *Scheduler) now() time.Time { return s.nowFunc() }

func (s *Scheduler) loadLocked() {
	if s.fs == nil {
		return
	}
	raw, err := s.fs.ReadFile(statePath)
	if err != nil {
		return
	}
	var st stateData
	if err := json.Unmarshal(raw, &st); err != nil {
		return
	}
	s.tasks = st.Tasks
}

func (s *Scheduler) saveLocked() error {
	if s.fs == nil {
		return errors.New("scheduler: filesystem not configured")
	}
	if err := s.fs.MkdirAll(path.Dir(statePath)); err != nil {
		return err
	}
	data, err := json.MarshalIndent(&stateData{Tasks: s.tasks}, "", "  ")
	if err != nil {
		return err
	}
	return s.fs.WriteFile(statePath, append(data, '\n'))
}

// LocalLocation returns the user's browser local timezone (UTC in tests).
func LocalLocation() *time.Location {
	return localLocation()
}

// ParseAt parses a reminder time: RFC3339, "YYYY-MM-DD HH:MM", or "HH:MM"
// (next occurrence, today or tomorrow, in local time).
func (s *Scheduler) ParseAt(spec string, now time.Time) (time.Time, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return time.Time{}, errors.New("time is required: use HH:MM (e.g. 18:00), YYYY-MM-DD HH:MM, or RFC3339")
	}
	loc := localLocation()
	localNow := now.In(loc)
	if t, err := time.Parse(time.RFC3339, spec); err == nil {
		return t.UTC(), nil
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, spec, loc); err == nil {
			if layout == "2006-01-02" {
				t = time.Date(t.Year(), t.Month(), t.Day(), 9, 0, 0, 0, loc)
			}
			return t.UTC(), nil
		}
	}
	for _, layout := range []string{"15:04", "15:04:05"} {
		if t, err := time.ParseInLocation(layout, spec, loc); err == nil {
			candidate := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), t.Hour(), t.Minute(), t.Second(), 0, loc)
			if !candidate.After(localNow) {
				candidate = candidate.AddDate(0, 0, 1)
			}
			return candidate.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid time %q: use HH:MM (e.g. 18:00), YYYY-MM-DD HH:MM, or RFC3339", spec)
}

// Add creates a scheduled reminder. repeat is "once" (default) or "daily".
func (s *Scheduler) Add(message, atSpec, repeat string) (*Task, error) {
	message = strings.TrimSpace(message)
	if message == "" {
		return nil, errors.New("message is required")
	}
	repeat = strings.ToLower(strings.TrimSpace(repeat))
	if repeat == "" {
		repeat = "once"
	}
	if repeat != "once" && repeat != "daily" {
		return nil, fmt.Errorf("invalid repeat %q: use once or daily", repeat)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	when, err := s.ParseAt(atSpec, now)
	if err != nil {
		return nil, err
	}
	if !when.After(now) {
		return nil, fmt.Errorf("scheduled time %s is in the past; choose a future time", when.In(localLocation()).Format("2006-01-02 15:04"))
	}
	task := &Task{
		ID:        "task-" + uuid.NewString()[:8],
		Message:   message,
		NextAt:    when,
		Repeat:    repeat,
		CreatedAt: now.UTC(),
	}
	s.tasks = append(s.tasks, task)
	if err := s.saveLocked(); err != nil {
		s.tasks = s.tasks[:len(s.tasks)-1]
		return nil, err
	}
	cp := *task
	return &cp, nil
}

func (s *Scheduler) List() []Task {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Task, 0, len(s.tasks))
	for _, t := range s.tasks {
		out = append(out, *t)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].NextAt.Before(out[j].NextAt) })
	return out
}

func (s *Scheduler) Remove(id string) (bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, errors.New("id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i, t := range s.tasks {
		if t.ID == id || strings.HasPrefix(t.ID, id) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, fmt.Errorf("task not found: %s", id)
	}
	removed := s.tasks[idx]
	s.tasks = append(s.tasks[:idx], s.tasks[idx+1:]...)
	if err := s.saveLocked(); err != nil {
		s.tasks = append(s.tasks, nil)
		copy(s.tasks[idx+1:], s.tasks[idx:])
		s.tasks[idx] = removed
		return false, err
	}
	return true, nil
}

// Clear removes all tasks.
func (s *Scheduler) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks = nil
	return s.saveLocked()
}

func (s *Scheduler) emitNotification(title, body, kind string, task *Task) {
	payload := map[string]any{
		"title": title,
		"body":  body,
		"kind":  kind,
	}
	if task != nil {
		payload["task_id"] = task.ID
		payload["scheduled_at"] = task.NextAt.In(localLocation()).Format(time.RFC3339)
		payload["repeat"] = task.Repeat
	}
	s.emit("notification", payload)
}

func formatLocal(t time.Time) string {
	return t.In(localLocation()).Format("2006-01-02 15:04")
}

// CheckMissed reports tasks whose scheduled time passed while Nene was not
// running. Once tasks are removed; daily tasks advance to their next future
// occurrence. It returns the number of missed tasks reported.
func (s *Scheduler) CheckMissed() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	missed := 0
	kept := make([]*Task, 0, len(s.tasks))
	var toNotify []*Task
	for _, t := range s.tasks {
		if t.NextAt.After(now) {
			kept = append(kept, t)
			continue
		}
		cp := *t
		toNotify = append(toNotify, &cp)
		missed++
		if t.Repeat == "daily" {
			next := t.NextAt
			for !next.After(now) {
				next = next.AddDate(0, 0, 1)
			}
			t.NextAt = next
			kept = append(kept, t)
		}
	}
	if missed == 0 {
		return 0
	}
	s.tasks = kept
	_ = s.saveLocked()
	for _, t := range toNotify {
		body := fmt.Sprintf("Nene 当时没有打开，原定于 %s 的提醒未执行：%s", formatLocal(t.NextAt), t.Message)
		s.emitNotification("Nene 错过的提醒", body, "missed", t)
	}
	return missed
}

// FireDue fires all tasks due at or before now and persists their new state.
func (s *Scheduler) FireDue() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	fired := 0
	var toNotify []*Task
	var nextTasks []*Task
	for _, t := range s.tasks {
		if t.NextAt.After(now) {
			nextTasks = append(nextTasks, t)
			continue
		}
		fired++
		runAt := now.UTC()
		t.LastRunAt = &runAt
		cp := *t
		toNotify = append(toNotify, &cp)
		if t.Repeat == "daily" {
			next := t.NextAt
			for !next.After(now) {
				next = next.AddDate(0, 0, 1)
			}
			t.NextAt = next
			nextTasks = append(nextTasks, t)
		}
	}
	if fired == 0 {
		return 0
	}
	s.tasks = nextTasks
	_ = s.saveLocked()
	for _, t := range toNotify {
		s.emitNotification("Nene 提醒", t.Message, "reminder", t)
	}
	return fired
}

// Run checks missed tasks once then polls for due tasks until ctx is done.
func (s *Scheduler) Run(ctx context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.mu.Unlock()
	s.CheckMissed()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.FireDue()
		}
	}
}
