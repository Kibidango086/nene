package scheduler

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nene-agent/nene/pkg/vfs"
)

func TestSchedulerAddFireAndDaily(t *testing.T) {
	fs, _ := vfs.New(vfs.NewMemoryBackend())
	var mu sync.Mutex
	var events []map[string]any
	s := New(fs, func(name string, payload any) {
		mu.Lock()
		defer mu.Unlock()
		if name == "notification" {
			if m, ok := payload.(map[string]any); ok {
				events = append(events, m)
			}
		}
	})
	base := time.Date(2026, 12, 29, 15, 0, 0, 0, time.Local)
	now := base
	s.SetNowFunc(func() time.Time { return now })

	task, err := s.Add("点外卖", "18:00", "daily")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if got := task.NextAt.In(time.Local).Format("2006-01-02 15:04"); got != "2026-12-29 18:00" {
		t.Fatalf("next = %s", got)
	}
	// before due: nothing fires
	now = base.Add(2 * time.Hour)
	if fired := s.FireDue(); fired != 0 {
		t.Fatalf("fired early: %d", fired)
	}
	// at due: fires once, daily advances to tomorrow
	now = base.Add(3 * time.Hour)
	if fired := s.FireDue(); fired != 1 {
		t.Fatalf("fired = %d, want 1", fired)
	}
	tasks := s.List()
	if len(tasks) != 1 || tasks[0].NextAt.In(time.Local).Format("2006-01-02 15:04") != "2026-12-30 18:00" {
		t.Fatalf("tasks after fire = %#v", tasks)
	}
	mu.Lock()
	if len(events) != 1 || !strings.Contains(events[0]["body"].(string), "点外卖") {
		t.Fatalf("events = %#v", events)
	}
	mu.Unlock()
	// remove
	ok, err := s.Remove(task.ID[:7])
	if err != nil || !ok {
		t.Fatalf("Remove: %v %v", ok, err)
	}
	if len(s.List()) != 0 {
		t.Fatalf("leftover tasks")
	}
}

func TestSchedulerMissedTasksOnBoot(t *testing.T) {
	fs, _ := vfs.New(vfs.NewMemoryBackend())
	base := time.Date(2026, 12, 29, 15, 0, 0, 0, time.Local)
	now := base
	var events []map[string]any
	s := New(fs, func(name string, payload any) {
		if name == "notification" {
			if m, ok := payload.(map[string]any); ok {
				events = append(events, m)
			}
		}
	})
	s.SetNowFunc(func() time.Time { return now })
	if _, err := s.Add("交房租", "2026-12-29 16:00", "once"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("喝水", "17:00", "daily"); err != nil {
		t.Fatal(err)
	}
	// Page was closed from 15:00 to 18:30; both tasks passed.
	now = base.Add(3*time.Hour + 30*time.Minute)
	missed := s.CheckMissed()
	if missed != 2 || len(events) != 2 {
		t.Fatalf("missed = %d events = %#v", missed, events)
	}
	for _, e := range events {
		if e["kind"] != "missed" || !strings.Contains(e["body"].(string), "没有打开") {
			t.Fatalf("missed event = %#v", e)
		}
	}
	// once task removed; daily task advanced to next future day
	tasks := s.List()
	if len(tasks) != 1 || tasks[0].Message != "喝水" {
		t.Fatalf("tasks after missed = %#v", tasks)
	}
	if !tasks[0].NextAt.After(now) {
		t.Fatalf("daily task not advanced: %v", tasks[0].NextAt)
	}
	// second check does not re-report
	if again := s.CheckMissed(); again != 0 {
		t.Fatalf("missed re-reported: %d", again)
	}
}

func TestSchedulerRunMissedAndStop(t *testing.T) {
	fs, _ := vfs.New(vfs.NewMemoryBackend())
	base := time.Date(2026, 12, 29, 15, 0, 0, 0, time.Local)
	now := base
	got := make(chan string, 1)
	s := New(fs, func(name string, payload any) {
		if name == "notification" {
			if m, ok := payload.(map[string]any); ok {
				got <- m["body"].(string)
			}
		}
	})
	s.SetNowFunc(func() time.Time { return now })
	if _, err := s.Add("取快递", "16:00", "once"); err != nil {
		t.Fatal(err)
	}
	now = base.Add(2 * time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	select {
	case body := <-got:
		if !strings.Contains(body, "取快递") || !strings.Contains(body, "没有打开") {
			t.Fatalf("body = %q", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for missed notification")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
}
