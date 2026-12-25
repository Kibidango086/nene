package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/nene-agent/nene/pkg/sessions"
)

type HistorySearchTool struct {
	parameters json.RawMessage
	store      *sessions.Store
	tc         ToolContext
	sessionID  string
}

func NewHistorySearchTool(store *sessions.Store) *HistorySearchTool {
	params := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"query": map[string]any{
				"type":        "string",
				"description": "Words to search for in this conversation's earlier messages (all terms are matched, including compacted history)",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum hits to return (1-20, default 10)",
				"minimum":     1,
				"maximum":     20,
			},
		},
		"required": []string{"query"},
	}
	paramsJSON, _ := json.Marshal(params)
	return &HistorySearchTool{parameters: paramsJSON, store: store}
}

func (t *HistorySearchTool) SetToolContext(tc ToolContext) { t.tc = tc }
func (t *HistorySearchTool) SetSessionID(id string)        { t.sessionID = id }
func (t *HistorySearchTool) Name() string                  { return "history_search" }
func (t *HistorySearchTool) Description() string {
	return "Search earlier messages in this conversation (including messages compacted out of the current context). Returns matching message ids, roles, sequence numbers and snippets. Use history_read to read full messages."
}
func (t *HistorySearchTool) Parameters() json.RawMessage { return t.parameters }

type historySearchArgs struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

func (t *HistorySearchTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	return nil, nil
}

func (t *HistorySearchTool) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	var a historySearchArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return ErrorResult("invalid arguments: " + err.Error()), nil
	}
	if a.Query == "" {
		return ErrorResult("query is required"), nil
	}
	sessionID := t.tc.SessionID
	if sessionID == "" {
		sessionID = t.sessionID
	}
	if t.store == nil || sessionID == "" {
		return ErrorResult("conversation history is not available"), nil
	}
	if a.Limit <= 0 {
		a.Limit = 10
	}
	if a.Limit > 20 {
		a.Limit = 20
	}
	msgs, err := t.store.SearchMessages(ctx, sessionID, a.Query, a.Limit)
	if err != nil {
		return ErrorResult("search history: " + err.Error()), nil
	}
	if len(msgs) == 0 {
		return OkResult("No matching messages found in this conversation."), nil
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Found %d matching messages:\n\n", len(msgs))
	for i, m := range msgs {
		snippet := strings.Join(strings.Fields(m.Content), " ")
		if len(snippet) > 300 {
			snippet = snippet[:300] + "…"
		}
		fmt.Fprintf(&sb, "%d. id=%s seq=%d role=%s: %s\n", i+1, m.ID, m.Seq, m.Role, snippet)
	}
	return OkResult(sb.String()), nil
}

type HistoryReadTool struct {
	parameters json.RawMessage
	store      *sessions.Store
	tc         ToolContext
	sessionID  string
}

func NewHistoryReadTool(store *sessions.Store) *HistoryReadTool {
	params := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"mode": map[string]any{
				"type":        "string",
				"enum":        []string{"items", "range", "tail"},
				"description": "items (by entries ids), range (from/to seq) or tail (messages before the current context, default)",
			},
			"entries": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "string"},
			},
			"around": map[string]any{
				"type":        "integer",
				"description": "For mode=items, include up to 5 neighbors on each side (default 0)",
				"minimum":     0,
				"maximum":     5,
			},
			"from": map[string]any{"type": "integer", "description": "Start seq for mode=range"},
			"to":   map[string]any{"type": "integer", "description": "End seq for mode=range"},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Max messages to scan for mode=range (1-50, default 20)",
				"minimum":     1,
				"maximum":     50,
			},
			"count": map[string]any{
				"type":        "integer",
				"description": "Number of messages for mode=tail (1-20, default 10)",
				"minimum":     1,
				"maximum":     20,
			},
		},
	}
	paramsJSON, _ := json.Marshal(params)
	return &HistoryReadTool{parameters: paramsJSON, store: store}
}

func (t *HistoryReadTool) SetToolContext(tc ToolContext) { t.tc = tc }
func (t *HistoryReadTool) SetSessionID(id string)        { t.sessionID = id }
func (t *HistoryReadTool) Name() string                  { return "history_read" }
func (t *HistoryReadTool) Description() string {
	return "Read earlier messages in this conversation by id, sequence range, or tail (messages before the current context). Tool results are omitted; only user, assistant and summary messages are quoted."
}
func (t *HistoryReadTool) Parameters() json.RawMessage { return t.parameters }

type historyReadArgs struct {
	Mode    string   `json:"mode"`
	Entries []string `json:"entries"`
	Around  int      `json:"around"`
	From    int      `json:"from"`
	To      int      `json:"to"`
	Limit   int      `json:"limit"`
	Count   int      `json:"count"`
}

func (t *HistoryReadTool) MakeApproval(args json.RawMessage) (*Approval, error) {
	return nil, nil
}

func (t *HistoryReadTool) Execute(ctx context.Context, args json.RawMessage) (Result, error) {
	var a historyReadArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return ErrorResult("invalid arguments: " + err.Error()), nil
	}
	sessionID := t.tc.SessionID
	if sessionID == "" {
		sessionID = t.sessionID
	}
	if t.store == nil || sessionID == "" {
		return ErrorResult("conversation history is not available"), nil
	}
	mode := a.Mode
	if mode == "" {
		mode = "tail"
	}

	var msgs []*sessions.Message
	var err error
	switch mode {
	case "items":
		if len(a.Entries) == 0 {
			return ErrorResult("entries is required for mode=items"), nil
		}
		around := a.Around
		if around < 0 {
			around = 0
		}
		if around > 5 {
			around = 5
		}
		seen := map[string]bool{}
		for _, id := range a.Entries {
			if len(msgs) >= 50 {
				break
			}
			var got []*sessions.Message
			if around > 0 {
				got, err = t.store.MessageAround(ctx, sessionID, id, around)
			} else {
				got, err = t.store.MessagesByIDs(ctx, sessionID, []string{id})
			}
			if err != nil {
				return ErrorResult("read history: " + err.Error()), nil
			}
			for _, m := range got {
				if !seen[m.ID] {
					seen[m.ID] = true
					msgs = append(msgs, m)
				}
			}
		}
		sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].Seq < msgs[j].Seq })
	case "range":
		limit := a.Limit
		if limit <= 0 {
			limit = 20
		}
		msgs, err = t.store.MessageRange(ctx, sessionID, a.From, a.To, limit)
		if err != nil {
			return ErrorResult("read history: " + err.Error()), nil
		}
	case "tail":
		count := a.Count
		if count <= 0 {
			count = 10
		}
		msgs, err = t.store.TailMessages(ctx, sessionID, count)
		if err != nil {
			return ErrorResult("read history: " + err.Error()), nil
		}
	default:
		return ErrorResult("mode must be items, range or tail"), nil
	}

	if len(msgs) == 0 {
		return OkResult("No messages found."), nil
	}

	var sb strings.Builder
	const maxChars = 50000
	total := 0
	for _, m := range msgs {
		if m.Role == "tool" {
			fmt.Fprintf(&sb, "[seq %d] tool: %s\n", m.Seq, m.ToolName)
			continue
		}
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		line := fmt.Sprintf("[seq %d] %s (id=%s):\n%s\n\n", m.Seq, m.Role, m.ID, m.Content)
		if total+len(line) > maxChars {
			sb.WriteString("…[truncated: read budget reached]\n")
			break
		}
		total += len(line)
		sb.WriteString(line)
	}
	return OkResult(fmt.Sprintf("<history conversation=%q>\n%s</history>", sessionID, strings.TrimRight(sb.String(), "\n"))), nil
}
