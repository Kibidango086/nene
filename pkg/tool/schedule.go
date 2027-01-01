package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nene-agent/nene/pkg/scheduler"
)

type ScheduleTool struct {
	parameters json.RawMessage
	sched      *scheduler.Scheduler
}

func NewScheduleTool(sched *scheduler.Scheduler) *ScheduleTool {
	params := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action": map[string]any{
				"type":        "string",
				"description": "add (default), list, or remove",
				"enum":        []string{"add", "list", "remove"},
			},
			"message": map[string]any{
				"type":        "string",
				"description": "Reminder text shown to the user when the task fires",
			},
			"at": map[string]any{
				"type":        "string",
				"description": "When to fire, in the user's local time: HH:MM (e.g. 18:00, next occurrence), YYYY-MM-DD HH:MM, or RFC3339",
			},
			"repeat": map[string]any{
				"type":        "string",
				"description": "once (default) or daily",
				"enum":        []string{"once", "daily"},
			},
			"id": map[string]any{
				"type":        "string",
				"description": "Task id to remove (from list/add)",
			},
		},
	}
	paramsJSON, _ := json.Marshal(params)
	return &ScheduleTool{parameters: paramsJSON, sched: sched}
}

func (t *ScheduleTool) Name() string { return "schedule" }
func (t *ScheduleTool) Description() string {
	return "Create, list, or remove scheduled reminders that fire while Nene is open in the browser (with a system notification and in-app toast). Times use the user's local timezone and accept HH:MM (like 18:00 for 6pm), YYYY-MM-DD HH:MM, or RFC3339; repeat is once or daily. Tasks missed while the browser was closed are reported to the user on the next open."
}
func (t *ScheduleTool) Parameters() json.RawMessage { return t.parameters }

type scheduleArgs struct {
	Action  string `json:"action"`
	Message string `json:"message"`
	At      string `json:"at"`
	Time    string `json:"time"`
	When    string `json:"when"`
	Repeat  string `json:"repeat"`
	ID      string `json:"id"`
}

func (a scheduleArgs) timeSpec() string {
	if strings.TrimSpace(a.At) != "" {
		return a.At
	}
	if strings.TrimSpace(a.Time) != "" {
		return a.Time
	}
	return a.When
}

func (t *ScheduleTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	var a scheduleArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, err
	}
	if strings.EqualFold(a.Action, "remove") || strings.EqualFold(a.Action, "list") {
		return nil, nil
	}
	return NewApproval("Agent wants to schedule a reminder", "Schedule at "+a.timeSpec()+": "+a.Message), nil
}

func (t *ScheduleTool) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	var a scheduleArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return ErrorResult("invalid arguments: " + err.Error() + " (expected action, message, at/time/when, repeat, id)"), nil
	}
	if t.sched == nil {
		return ErrorResult("schedule: scheduler is not configured"), nil
	}
	action := strings.ToLower(strings.TrimSpace(a.Action))
	if action == "" {
		action = "add"
	}
	switch action {
	case "add", "create":
		if strings.TrimSpace(a.Message) == "" {
			return ErrorResult("schedule: message is required"), nil
		}
		spec := a.timeSpec()
		if strings.TrimSpace(spec) == "" {
			return ErrorResult("schedule: at is required (HH:MM like 18:00, YYYY-MM-DD HH:MM, or RFC3339)"), nil
		}
		task, err := t.sched.Add(a.Message, spec, a.Repeat)
		if err != nil {
			return ErrorResult("schedule: " + err.Error()), nil
		}
		local := task.NextAt.In(scheduler.LocalLocation()).Format("2006-01-02 15:04")
		return OkResult(fmt.Sprintf("Scheduled %s (%s, repeat=%s): %s", task.ID, local, task.Repeat, task.Message)), nil
	case "list":
		tasks := t.sched.List()
		if len(tasks) == 0 {
			return OkResult("No scheduled reminders."), nil
		}
		var sb strings.Builder
		for _, task := range tasks {
			local := task.NextAt.In(scheduler.LocalLocation()).Format("2006-01-02 15:04")
			fmt.Fprintf(&sb, "%s  %s  [%s]  %s\n", task.ID, local, task.Repeat, task.Message)
		}
		return OkResult(strings.TrimRight(sb.String(), "\n")), nil
	case "remove", "delete", "cancel":
		if strings.TrimSpace(a.ID) == "" {
			return ErrorResult("schedule: id is required for remove (use action=list to see ids)"), nil
		}
		ok, err := t.sched.Remove(a.ID)
		if err != nil || !ok {
			msg := "task not found"
			if err != nil {
				msg = err.Error()
			}
			return ErrorResult("schedule: " + msg), nil
		}
		return OkResult("Removed scheduled task " + a.ID), nil
	default:
		return ErrorResult("schedule: unknown action " + action + "; use add, list, or remove"), nil
	}
}
