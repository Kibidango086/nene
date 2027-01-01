package tool

import (
	"context"
	"encoding/json"
	"strings"
)

// Notifier emits a browser notification event through the host.
type Notifier func(title, body string) error

type NotifyTool struct {
	parameters json.RawMessage
	notifier   Notifier
}

func NewNotifyTool(notifier Notifier) *NotifyTool {
	params := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"title": map[string]any{
				"type":        "string",
				"description": "Notification title",
			},
			"body": map[string]any{
				"type":        "string",
				"description": "Notification body text (message is accepted as an alias)",
			},
		},
		"required": []string{"title", "body"},
	}
	paramsJSON, _ := json.Marshal(params)
	return &NotifyTool{parameters: paramsJSON, notifier: notifier}
}

func (t *NotifyTool) Name() string { return "notify" }
func (t *NotifyTool) Description() string {
	return "Send a browser system notification to the user (title + body). The browser may ask for notification permission the first time; if permission is denied, Nene still shows an in-app toast."
}
func (t *NotifyTool) Parameters() json.RawMessage { return t.parameters }

type notifyArgs struct {
	Title   string `json:"title"`
	Body    string `json:"body"`
	Message string `json:"message"`
	Text    string `json:"text"`
}

func (t *NotifyTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	var a notifyArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, err
	}
	return NewApproval("Agent wants to send a browser notification", a.Title+": "+a.body()), nil
}

func (a notifyArgs) body() string {
	if strings.TrimSpace(a.Body) != "" {
		return a.Body
	}
	if strings.TrimSpace(a.Message) != "" {
		return a.Message
	}
	return a.Text
}

func (t *NotifyTool) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	var a notifyArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return ErrorResult("invalid arguments: " + err.Error() + " (expected title and body/message)"), nil
	}
	if strings.TrimSpace(a.Title) == "" {
		return ErrorResult("notify: title is required"), nil
	}
	body := strings.TrimSpace(a.body())
	if body == "" {
		return ErrorResult("notify: body is required (body or message)"), nil
	}
	if t.notifier == nil {
		return ErrorResult("notify: notifier is not configured"), nil
	}
	if err := t.notifier(a.Title, body); err != nil {
		return ErrorResult("notify: " + err.Error()), nil
	}
	return OkResult("Notification requested: " + a.Title + " — " + body), nil
}
