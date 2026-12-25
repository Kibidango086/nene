package agent

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nene-agent/nene/pkg/bus"
	"github.com/nene-agent/nene/pkg/memory"
	"github.com/nene-agent/nene/pkg/model"
	"github.com/nene-agent/nene/pkg/prompt"
	"github.com/nene-agent/nene/pkg/sessions"
)

// SessionFactory builds a session for a session key.
type SessionFactory func(sessionKey string) *Session

// SessionSpec is everything needed to build a session, including persisted
// history and the resolved model.
type SessionSpec struct {
	Key        string
	Channel    string
	ChatID     string
	UserID     string
	Username   string
	SessionID  string
	ProviderID string
	Model      string
	History    []model.Message
}

// SessionBuilder builds a Session from a spec (used when session persistence
// and model switching are enabled).
type SessionBuilder func(spec SessionSpec) *Session

// ProviderResolver resolves a provider/model specifier to a provider.
type ProviderResolver func(providerID, modelName string) (model.Provider, string, string, error)

// DispatcherOptions configures optional features of the dispatcher.
type DispatcherOptions struct {
	Builder         SessionBuilder
	Store           *sessions.Store
	Memory          memory.Memory
	Prompt          *prompt.Engine
	ResolveProvider ProviderResolver
	ModelCatalog    func() string
	DefaultProvider string
	DefaultModel    string
	SleepOptions    memory.SleepOptions
	OnTurnComplete  func(ctx context.Context, sessionID, userID, username, transcript string)
	Logger          *slog.Logger
}

// Dispatcher consumes inbound messages from the bus and routes them to
// per-session workers. Each session processes its messages in order, while
// different sessions run concurrently.
type Dispatcher struct {
	bus     *bus.MessageBus
	factory SessionFactory
	opts    DispatcherOptions
	logger  *slog.Logger

	mu      sync.Mutex
	workers map[string]*sessionWorker
	wg      sync.WaitGroup
}

type sessionWorker struct {
	session  *Session
	queue    chan bus.InboundMessage
	titleSet bool
}

func NewDispatcher(messageBus *bus.MessageBus, factory SessionFactory, logger *slog.Logger) *Dispatcher {
	return NewDispatcherWithOptions(messageBus, DispatcherOptions{Logger: logger}, factory)
}

func NewDispatcherWithOptions(messageBus *bus.MessageBus, opts DispatcherOptions, factory SessionFactory) *Dispatcher {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Dispatcher{
		bus:     messageBus,
		factory: factory,
		opts:    opts,
		logger:  logger,
		workers: make(map[string]*sessionWorker),
	}
}

// Run consumes inbound messages until ctx is cancelled. It blocks until all
// session workers have stopped.
func (d *Dispatcher) Run(ctx context.Context) error {
	defer d.wg.Wait()

	for {
		msg, ok := d.bus.ConsumeInbound(ctx)
		if !ok {
			return nil
		}

		worker := d.workerFor(ctx, msg)
		select {
		case worker.queue <- msg:
		case <-ctx.Done():
			return nil
		}
	}
}

func userIDOf(msg bus.InboundMessage) string {
	if msg.Metadata != nil {
		if v := msg.Metadata["user_id"]; v != "" {
			return v
		}
	}
	if id, _, ok := strings.Cut(msg.SenderID, "|"); ok {
		return id
	}
	return msg.SenderID
}

func usernameOf(msg bus.InboundMessage) string {
	if msg.Metadata != nil {
		if v := msg.Metadata["username"]; v != "" {
			return v
		}
	}
	if _, u, ok := strings.Cut(msg.SenderID, "|"); ok {
		return u
	}
	return ""
}

func (d *Dispatcher) workerFor(ctx context.Context, msg bus.InboundMessage) *sessionWorker {
	d.mu.Lock()
	defer d.mu.Unlock()

	if w, ok := d.workers[msg.SessionKey]; ok {
		return w
	}

	uid := userIDOf(msg)
	uname := usernameOf(msg)
	spec := SessionSpec{
		Key:        msg.SessionKey,
		Channel:    msg.Channel,
		ChatID:     msg.ChatID,
		UserID:     uid,
		Username:   uname,
		ProviderID: d.opts.DefaultProvider,
		Model:      d.opts.DefaultModel,
	}

	var titleSet bool
	if d.opts.Store != nil {
		row, err := d.opts.Store.LatestSession(ctx, msg.SessionKey)
		if err != nil {
			d.logger.Warn("load latest session failed", "key", msg.SessionKey, "err", err)
		}
		if row == nil {
			row, err = d.opts.Store.CreateSession(ctx, msg.SessionKey, msg.Channel, msg.ChatID, uid, uname, spec.ProviderID, spec.Model)
			if err != nil {
				d.logger.Error("create session failed", "key", msg.SessionKey, "err", err)
			}
		}
		if row != nil {
			spec.SessionID = row.ID
			if row.ModelLocked {
				if row.Provider != "" {
					spec.ProviderID = row.Provider
				}
				if row.Model != "" {
					spec.Model = row.Model
				}
			} else if d.opts.Store != nil {
				// Sessions follow the global default provider/model unless the
				// user explicitly chose a model with /model.
				_ = d.opts.Store.SetSessionModelDefault(ctx, row.ID, spec.ProviderID, spec.Model)
			}
			titleSet = row.Title != ""
			msgs, err := d.opts.Store.ContextMessages(ctx, row.ID)
			if err != nil {
				d.logger.Warn("load session messages failed", "session", row.ID, "err", err)
			}
			spec.History = toModelMessages(msgs)
		}
	}

	var sess *Session
	if d.opts.Builder != nil {
		sess = d.opts.Builder(spec)
	} else {
		sess = d.factory(msg.SessionKey)
	}

	w := &sessionWorker{
		session:  sess,
		queue:    make(chan bus.InboundMessage, 16),
		titleSet: titleSet,
	}
	d.workers[msg.SessionKey] = w

	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.runWorker(ctx, w)
	}()
	return w
}

func toModelMessages(msgs []*sessions.Message) []model.Message {
	out := make([]model.Message, 0, len(msgs))
	for _, m := range msgs {
		switch m.Role {
		case "summary":
			out = append(out, model.Message{Role: "user", Content: "## Conversation Summary\n" + m.Content})
		case "user":
			out = append(out, model.Message{Role: m.Role, Content: m.Content, Images: append([]string(nil), m.Images...)})
		case "assistant":
			out = append(out, model.Message{Role: m.Role, Content: m.Content, ToolCalls: m.ToolCalls})
		case "tool":
			out = append(out, model.Message{Role: "tool", Content: m.Content, ToolCallID: m.ToolCallID, Name: m.ToolName})
		}
	}
	return out
}

func (d *Dispatcher) runWorker(ctx context.Context, w *sessionWorker) {
	for {
		select {
		case <-ctx.Done():
			return
		case msg := <-w.queue:
			d.handle(ctx, w, msg)
		}
	}
}

func (d *Dispatcher) handle(ctx context.Context, w *sessionWorker, msg bus.InboundMessage) {
	defer func() {
		if r := recover(); r != nil {
			d.logger.Error("panic while handling message", "session", msg.SessionKey, "panic", r)
		}
	}()

	if d.handleCommand(ctx, w, msg) {
		return
	}

	// Prompt templates: /name args expands a template into the message.
	if strings.HasPrefix(strings.TrimSpace(msg.Content), "/") && d.opts.Prompt != nil {
		content := strings.TrimSpace(msg.Content)
		cmd, args, _ := strings.Cut(content, " ")
		name := strings.TrimPrefix(cmd, "/")
		if t, ok := d.opts.Prompt.FindTemplate(name); ok {
			msg.Content = prompt.ExpandTemplate(t, strings.TrimSpace(args))
			if msg.Metadata == nil {
				msg.Metadata = map[string]string{}
			}
			msg.Metadata["template"] = name
		}
	}

	// @ mentions: @file:, @skill:, @person:, @memory:.
	if d.opts.Prompt != nil {
		msg.Content, _ = d.opts.Prompt.ExpandMentions(msg.Content, func(kind, arg string) (string, bool) {
			return d.resolveMention(w, msg, kind, arg)
		})
	}

	uid := userIDOf(msg)
	uname := usernameOf(msg)
	sessionID := w.session.SessionID()

	if err := w.session.ProcessMessage(ctx, msg); err != nil {
		d.logger.Error("process message failed", "session", msg.SessionKey, "err", err)
		return
	}

	if d.opts.Store != nil && sessionID != "" && !w.titleSet {
		if title := w.session.Title(); title != "" {
			if err := d.opts.Store.SetSessionTitle(ctx, sessionID, title); err == nil {
				w.titleSet = true
			}
		}
	}

	if d.opts.OnTurnComplete != nil {
		transcript := memory.BuildTranscript(w.session.Messages(), 12000)
		if transcript != "" {
			go func(sid, uid, uname, transcript string) {
				cctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
				defer cancel()
				d.opts.OnTurnComplete(cctx, sid, uid, uname, transcript)
			}(sessionID, uid, uname, transcript)
		}
	}
}

func (d *Dispatcher) resolveMention(w *sessionWorker, msg bus.InboundMessage, kind, arg string) (string, bool) {
	switch kind {
	case "person":
		if d.opts.Memory == nil {
			return "", false
		}
		if fm, ok := d.opts.Memory.(interface{ Files() *memory.Files }); ok {
			if content, found, err := fm.Files().ReadPerson(arg); err == nil && found {
				return content, true
			}
		}
		return "", false
	case "memory":
		if d.opts.Memory == nil {
			return "", false
		}
		entries, err := d.opts.Memory.Recall(context.Background(), &memory.RecallRequest{
			Query:     arg,
			Limit:     5,
			UserID:    userIDOf(msg),
			SessionID: w.session.SessionID(),
		})
		if err != nil || len(entries) == 0 {
			return "", false
		}
		return memory.FormatEntries(entries), true
	}
	return "", false
}

func (d *Dispatcher) handleCommand(ctx context.Context, w *sessionWorker, msg bus.InboundMessage) bool {
	content := strings.TrimSpace(msg.Content)
	if !strings.HasPrefix(content, "/") {
		return false
	}
	cmd, args, _ := strings.Cut(content, " ")
	name := strings.ToLower(strings.TrimPrefix(cmd, "/"))
	args = strings.TrimSpace(args)

	switch name {
	case "help", "start":
		d.reply(msg, d.helpText())
		return true
	case "new":
		d.cmdNew(ctx, w, msg)
		return true
	case "clear", "reset":
		d.cmdReset(ctx, w, msg)
		return true
	case "sessions":
		d.cmdSessions(ctx, msg)
		return true
	case "resume", "switch":
		d.cmdResume(ctx, w, msg, args)
		return true
	case "rename", "title":
		d.cmdRename(ctx, w, msg, args)
		return true
	case "model":
		d.cmdModel(ctx, w, msg, args)
		return true
	case "compact":
		d.cmdCompact(ctx, w, msg, args)
		return true
	case "handoff":
		d.cmdHandoff(ctx, w, msg, args)
		return true
	case "export":
		d.cmdExport(ctx, w, msg)
		return true
	case "memory":
		d.cmdMemory(ctx, msg, args)
		return true
	case "status":
		d.cmdStatus(w, msg)
		return true
	case "skills":
		d.cmdSkills(msg)
		return true
	case "templates", "commands":
		d.cmdTemplates(msg)
		return true
	}

	// Unknown slash command: if a template exists it is expanded later.
	if d.opts.Prompt != nil {
		if _, ok := d.opts.Prompt.FindTemplate(name); ok {
			return false
		}
	}
	d.reply(msg, fmt.Sprintf("Unknown command /%s. Use /help to see available commands.", name))
	return true
}

func (d *Dispatcher) reply(msg bus.InboundMessage, content string) {
	if d.bus == nil || content == "" {
		return
	}
	d.bus.PublishOutbound(bus.OutboundMessage{
		Channel: msg.Channel,
		ChatID:  msg.ChatID,
		Content: content,
	})
}

func (d *Dispatcher) helpText() string {
	var sb strings.Builder
	sb.WriteString("Nene — a lightweight AI agent on Telegram.\n\n")
	sb.WriteString("Conversation:\n")
	sb.WriteString("/new, /clear, /reset   Start a new conversation\n")
	sb.WriteString("/sessions             List recent conversations\n")
	sb.WriteString("/resume <n|id>        Resume a conversation\n")
	sb.WriteString("/rename <title>       Rename this conversation\n")
	sb.WriteString("/compact [instruction] Summarize and compact the context\n")
	sb.WriteString("/handoff <text>       Replace the context with your handoff text\n")
	sb.WriteString("/export               Export this conversation as Markdown\n")
	sb.WriteString("/model [provider/model] Show or switch the model\n")
	sb.WriteString("/status               Show session status\n\n")
	sb.WriteString("Memory & prompt:\n")
	sb.WriteString("/memory [stats|list|search <q>|archive|restore <id>|sleep]\n")
	sb.WriteString("/skills               List available skills\n")
	sb.WriteString("/templates            List prompt templates\n\n")
	sb.WriteString("Mentions:\n")
	sb.WriteString("@file:<path>  @skill:<name>  @person:<name>  @memory:<query>\n\n")
	if d.opts.Prompt != nil {
		if templates := d.opts.Prompt.Templates(); len(templates) > 0 {
			sb.WriteString("Prompt templates (send /name args):\n")
			for _, t := range templates {
				fmt.Fprintf(&sb, "/%s — %s\n", t.Name, t.Description)
			}
			sb.WriteString("\n")
		}
	}
	sb.WriteString("Just send a message to talk to the agent.")
	return sb.String()
}

// ResetChannel archives every active session of a channel and replaces live
// workers with fresh empty sessions. Used by the "Reset Telegram context"
// settings action.
func (d *Dispatcher) ResetChannel(ctx context.Context, channel string) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	archived := 0
	if d.opts.Store != nil {
		n, err := d.opts.Store.ArchiveSessionsByChannel(ctx, channel)
		if err != nil {
			return 0, err
		}
		archived = n
	}
	prefix := channel + ":"
	for key, w := range d.workers {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		chatID := strings.TrimPrefix(key, prefix)
		pid, modelName := w.session.Model()
		if pid == "" {
			pid = d.opts.DefaultProvider
		}
		if modelName == "" {
			modelName = d.opts.DefaultModel
		}
		spec := SessionSpec{
			Key:        key,
			Channel:    channel,
			ChatID:     chatID,
			ProviderID: pid,
			Model:      modelName,
		}
		if d.opts.Store != nil {
			row, err := d.opts.Store.CreateSession(ctx, key, channel, chatID, "", "", pid, modelName)
			if err != nil {
				d.logger.Warn("reset channel create session failed", "key", key, "err", err)
			} else if row != nil {
				spec.SessionID = row.ID
			}
		}
		if d.opts.Builder != nil {
			w.session = d.opts.Builder(spec)
		} else {
			w.session = d.factory(key)
		}
		w.titleSet = false
		archived++
	}
	return archived, nil
}

func (d *Dispatcher) cmdNew(ctx context.Context, w *sessionWorker, msg bus.InboundMessage) {
	// Starting a new conversation keeps previous conversations intact.
	d.startNewConversation(ctx, w, msg, false)
}

func (d *Dispatcher) cmdReset(ctx context.Context, w *sessionWorker, msg bus.InboundMessage) {
	// Explicitly resetting a conversation archives the old context.
	d.startNewConversation(ctx, w, msg, true)
}

func (d *Dispatcher) startNewConversation(ctx context.Context, w *sessionWorker, msg bus.InboundMessage, archiveOld bool) {
	if d.opts.Store == nil {
		w.session.Clear()
		d.reply(msg, "Conversation cleared.")
		return
	}
	oldID := w.session.SessionID()
	if oldID != "" {
		// Already on an empty new conversation: keep it instead of creating
		// another empty session.
		if msgs, err := d.opts.Store.AllMessages(ctx, oldID); err == nil && len(msgs) == 0 {
			d.reply(msg, "New conversation started.")
			return
		}
		if archiveOld {
			if err := d.opts.Store.ArchiveSession(ctx, oldID); err != nil {
				d.logger.Warn("archive session failed", "session", oldID, "err", err)
			}
		}
	}
	_, _ = w.session.Model()
	pid := d.opts.DefaultProvider
	modelName := d.opts.DefaultModel
	if pid == "" || modelName == "" {
		pid, modelName = w.session.Model()
	}
	uid := userIDOf(msg)
	uname := usernameOf(msg)
	row, err := d.opts.Store.CreateSession(ctx, msg.SessionKey, msg.Channel, msg.ChatID, uid, uname, pid, modelName)
	if err != nil {
		d.reply(msg, "Could not start a new conversation: "+err.Error())
		return
	}
	spec := SessionSpec{
		Key:        msg.SessionKey,
		Channel:    msg.Channel,
		ChatID:     msg.ChatID,
		UserID:     uid,
		Username:   uname,
		SessionID:  row.ID,
		ProviderID: pid,
		Model:      modelName,
	}
	if d.opts.Builder != nil {
		w.session = d.opts.Builder(spec)
	} else {
		w.session = d.factory(msg.SessionKey)
	}
	w.titleSet = false
	d.reply(msg, "New conversation started.")
}

func (d *Dispatcher) cmdSessions(ctx context.Context, msg bus.InboundMessage) {
	if d.opts.Store == nil {
		d.reply(msg, "Session persistence is not enabled.")
		return
	}
	rows, err := d.opts.Store.ListSessions(ctx, msg.SessionKey, 10)
	if err != nil {
		d.reply(msg, "Failed to list sessions: "+err.Error())
		return
	}
	if len(rows) == 0 {
		d.reply(msg, "No conversations yet.")
		return
	}
	var sb strings.Builder
	sb.WriteString("Recent conversations:\n")
	for i, r := range rows {
		title := r.Title
		if title == "" {
			title = "(untitled)"
		}
		status := ""
		if r.Archived {
			status = " [archived]"
		}
		fmt.Fprintf(&sb, "%d. %s%s\n   id: %s · model: %s · updated: %s\n",
			i+1, title, status, r.ID[:min(8, len(r.ID))], r.Model, r.UpdatedAt.Local().Format("2006-01-02 15:04"))
	}
	sb.WriteString("\nUse /resume <number|id> to switch.")
	d.reply(msg, strings.TrimRight(sb.String(), "\n"))
}

func (d *Dispatcher) cmdResume(ctx context.Context, w *sessionWorker, msg bus.InboundMessage, args string) {
	if d.opts.Store == nil {
		d.reply(msg, "Session persistence is not enabled.")
		return
	}
	if args == "" {
		d.reply(msg, "Usage: /resume <number|id>")
		return
	}
	rows, err := d.opts.Store.ListSessions(ctx, msg.SessionKey, 20)
	if err != nil {
		d.reply(msg, "Failed to load sessions: "+err.Error())
		return
	}
	var target *sessions.Session
	if n := atoiSafe(args); n > 0 && n <= len(rows) {
		target = rows[n-1]
	}
	if target == nil {
		for _, r := range rows {
			if r.ID == args || strings.HasPrefix(r.ID, args) {
				target = r
				break
			}
		}
	}
	if target == nil {
		d.reply(msg, "Conversation not found: "+args)
		return
	}
	if err := d.opts.Store.UnarchiveSession(ctx, target.ID); err != nil {
		d.logger.Warn("unarchive session failed", "session", target.ID, "err", err)
	}
	msgs, err := d.opts.Store.ContextMessages(ctx, target.ID)
	if err != nil {
		d.reply(msg, "Failed to load conversation: "+err.Error())
		return
	}
	pid := target.Provider
	modelName := target.Model
	if !target.ModelLocked {
		pid = d.opts.DefaultProvider
		modelName = d.opts.DefaultModel
	}
	if pid == "" {
		pid = d.opts.DefaultProvider
	}
	if modelName == "" {
		modelName = d.opts.DefaultModel
	}
	if !target.ModelLocked && d.opts.Store != nil {
		_ = d.opts.Store.SetSessionModelDefault(ctx, target.ID, pid, modelName)
	}
	spec := SessionSpec{
		Key:        msg.SessionKey,
		Channel:    msg.Channel,
		ChatID:     msg.ChatID,
		UserID:     userIDOf(msg),
		Username:   usernameOf(msg),
		SessionID:  target.ID,
		ProviderID: pid,
		Model:      modelName,
		History:    toModelMessages(msgs),
	}
	if d.opts.Builder != nil {
		w.session = d.opts.Builder(spec)
	} else {
		w.session = d.factory(msg.SessionKey)
	}
	w.titleSet = target.Title != ""
	title := target.Title
	if title == "" {
		title = target.ID[:min(8, len(target.ID))]
	}
	d.reply(msg, fmt.Sprintf("Resumed conversation: %s", title))
}

func (d *Dispatcher) cmdRename(ctx context.Context, w *sessionWorker, msg bus.InboundMessage, args string) {
	if d.opts.Store == nil {
		d.reply(msg, "Session persistence is not enabled.")
		return
	}
	if args == "" {
		d.reply(msg, "Usage: /rename <title>")
		return
	}
	if err := d.opts.Store.SetSessionTitle(ctx, w.session.SessionID(), args); err != nil {
		d.reply(msg, "Rename failed: "+err.Error())
		return
	}
	w.titleSet = true
	d.reply(msg, "Renamed to: "+args)
}

func (d *Dispatcher) cmdModel(ctx context.Context, w *sessionWorker, msg bus.InboundMessage, args string) {
	pid, modelName := w.session.Model()
	if args == "" {
		var sb strings.Builder
		fmt.Fprintf(&sb, "Current model: %s/%s\n", pid, modelName)
		if d.opts.ModelCatalog != nil {
			if catalog := d.opts.ModelCatalog(); catalog != "" {
				sb.WriteString("\n" + catalog)
			}
		}
		sb.WriteString("\nUse /model <provider/model> or /model <model> to switch, or /model reset to follow the default.")
		d.reply(msg, sb.String())
		return
	}
	if d.opts.ResolveProvider == nil {
		d.reply(msg, "Model switching is not configured.")
		return
	}
	if strings.EqualFold(args, "reset") || strings.EqualFold(args, "default") {
		provider, newPID, newModel, err := d.opts.ResolveProvider("", "")
		if err != nil {
			d.reply(msg, ""+err.Error())
			return
		}
		w.session.SetModel(provider, newPID, newModel)
		if d.opts.Store != nil && w.session.SessionID() != "" {
			if err := d.opts.Store.SetSessionModelDefault(ctx, w.session.SessionID(), newPID, newModel); err != nil {
				d.logger.Warn("persist session model failed", "err", err)
			}
		}
		d.reply(msg, fmt.Sprintf("Model reset to default %s/%s", newPID, newModel))
		return
	}
	provider, newPID, newModel, err := d.opts.ResolveProvider("", args)
	if err != nil {
		d.reply(msg, ""+err.Error())
		return
	}
	w.session.SetModel(provider, newPID, newModel)
	if d.opts.Store != nil && w.session.SessionID() != "" {
		if err := d.opts.Store.SetSessionModel(ctx, w.session.SessionID(), newPID, newModel); err != nil {
			d.logger.Warn("persist session model failed", "err", err)
		}
	}
	d.reply(msg, fmt.Sprintf("Model switched to %s/%s", newPID, newModel))
}

func (d *Dispatcher) cmdCompact(ctx context.Context, w *sessionWorker, msg bus.InboundMessage, args string) {
	summary, err := w.session.Compact(ctx, args)
	if err != nil {
		d.reply(msg, "Compaction failed: "+err.Error())
		return
	}
	d.reply(msg, "Conversation compacted. Summary:\n\n"+summary)
}

func (d *Dispatcher) cmdHandoff(ctx context.Context, w *sessionWorker, msg bus.InboundMessage, args string) {
	if args == "" {
		d.reply(msg, "Usage: /handoff <text to continue with>")
		return
	}
	if err := w.session.Handoff(ctx, args); err != nil {
		d.reply(msg, "Handoff failed: "+err.Error())
		return
	}
	d.reply(msg, "Handoff applied: the context now starts from your text.")
}

func (d *Dispatcher) cmdExport(ctx context.Context, w *sessionWorker, msg bus.InboundMessage) {
	var sb strings.Builder
	sb.WriteString("# Nene conversation\n\n")
	sid := w.session.SessionID()
	fmt.Fprintf(&sb, "Session: `%s`\n\n", sid)
	if d.opts.Store != nil && sid != "" {
		if row, err := d.opts.Store.GetSession(ctx, sid); err == nil && row != nil {
			if row.Title != "" {
				fmt.Fprintf(&sb, "Title: %s\n\n", row.Title)
			}
		}
		if msgs, err := d.opts.Store.AllMessages(ctx, sid); err == nil && len(msgs) > 0 {
			for _, m := range msgs {
				writeExportMessage(&sb, m.Role, m.Content, m.ToolCalls, m.ToolName)
			}
			d.reply(msg, strings.TrimRight(sb.String(), "\n"))
			return
		}
	}
	for _, m := range w.session.Messages() {
		if m.Role == "system" {
			continue
		}
		writeExportMessage(&sb, m.Role, m.Content, m.ToolCalls, m.Name)
	}
	d.reply(msg, strings.TrimRight(sb.String(), "\n"))
}

func writeExportMessage(sb *strings.Builder, role, content string, toolCalls []model.ToolCall, toolName string) {
	switch role {
	case "tool":
		if toolName != "" {
			fmt.Fprintf(sb, "> tool `%s`: %s\n\n", toolName, content)
		}
	case "summary":
		fmt.Fprintf(sb, "## Summary\n\n%s\n\n", content)
	default:
		fmt.Fprintf(sb, "## %s\n\n%s\n\n", role, content)
	}
	for _, tc := range toolCalls {
		fmt.Fprintf(sb, "_tool call: %s %s_\n\n", tc.Function.Name, tc.Function.Arguments)
	}
}

func (d *Dispatcher) cmdMemory(ctx context.Context, msg bus.InboundMessage, args string) {
	if d.opts.Memory == nil {
		d.reply(msg, "Memory is not enabled.")
		return
	}
	sub, rest, _ := strings.Cut(args, " ")
	sub = strings.ToLower(strings.TrimSpace(sub))
	rest = strings.TrimSpace(rest)

	switch sub {
	case "", "stats":
		var sb strings.Builder
		if arch, ok := d.opts.Memory.(memory.Archiver); ok {
			if st, err := arch.Stats(ctx); err == nil {
				fmt.Fprintf(&sb, "Memory stats:\n- total: %d\n- temporary: %d (expired: %d)\n- archived: %d\n- sleep runs: %d\n",
					st.Total, st.Temporary, st.Expired, st.Archived, st.SleepRuns)
				cats := make([]string, 0, len(st.ByCategory))
				for k := range st.ByCategory {
					cats = append(cats, k)
				}
				sort.Strings(cats)
				for _, k := range cats {
					fmt.Fprintf(&sb, "- %s: %d\n", k, st.ByCategory[k])
				}
				if st.LastSleep != nil {
					ls := st.LastSleep
					fmt.Fprintf(&sb, "- last sleep: %s (%s) examined %d, archived exact %d, expired %d, orphan %d, similarity %d\n",
						ls.StartedAt.Local().Format("2006-01-02 15:04"), ls.Status, ls.Examined,
						ls.ArchivedExact, ls.ArchivedExpired, ls.ArchivedOrphan, ls.ArchivedSimilarity)
				}
				d.reply(msg, strings.TrimRight(sb.String(), "\n"))
				return
			}
		}
		n, _ := d.opts.Memory.Count(ctx)
		d.reply(msg, fmt.Sprintf("Memory entries: %d", n))

	case "list":
		limit := 20
		if n := atoiSafe(rest); n > 0 {
			limit = n
		}
		entries, err := d.opts.Memory.List(ctx, &memory.ListRequest{Limit: limit, UserID: userIDOf(msg)})
		if err != nil {
			d.reply(msg, ""+err.Error())
			return
		}
		if len(entries) == 0 {
			d.reply(msg, "No memories stored.")
			return
		}
		var sb strings.Builder
		for i, e := range entries {
			content := strings.Join(strings.Fields(e.Content), " ")
			if len(content) > 120 {
				content = content[:120] + "…"
			}
			fmt.Fprintf(&sb, "%d. [%s/%s] (%s) %s\n", i+1, e.Category, e.Durability, e.Key, content)
		}
		d.reply(msg, strings.TrimRight(sb.String(), "\n"))

	case "search":
		if rest == "" {
			d.reply(msg, "Usage: /memory search <query>")
			return
		}
		entries, err := d.opts.Memory.Recall(ctx, &memory.RecallRequest{
			Query:  rest,
			Limit:  10,
			UserID: userIDOf(msg),
		})
		if err != nil {
			d.reply(msg, ""+err.Error())
			return
		}
		if len(entries) == 0 {
			d.reply(msg, "No matching memories.")
			return
		}
		d.reply(msg, memory.FormatEntries(entries))

	case "archive":
		arch, ok := d.opts.Memory.(memory.Archiver)
		if !ok {
			d.reply(msg, "Memory archive is not available.")
			return
		}
		entries, err := arch.ListArchive(ctx, 10)
		if err != nil {
			d.reply(msg, ""+err.Error())
			return
		}
		if len(entries) == 0 {
			d.reply(msg, "Memory archive is empty.")
			return
		}
		var sb strings.Builder
		for i, a := range entries {
			content := strings.Join(strings.Fields(a.Content), " ")
			if len(content) > 100 {
				content = content[:100] + "…"
			}
			fmt.Fprintf(&sb, "%d. [%s] %s\n   archive_id: %s\n", i+1, a.ArchivedReason, content, a.ArchiveID)
		}
		sb.WriteString("\nUse /memory restore <archive_id> to restore an entry.")
		d.reply(msg, strings.TrimRight(sb.String(), "\n"))

	case "restore":
		arch, ok := d.opts.Memory.(memory.Archiver)
		if !ok || rest == "" {
			d.reply(msg, "Usage: /memory restore <archive_id>")
			return
		}
		entry, err := arch.Restore(ctx, rest)
		if err != nil {
			d.reply(msg, ""+err.Error())
			return
		}
		d.reply(msg, fmt.Sprintf("Restored memory: %s", entry.Content))

	case "sleep":
		arch, ok := d.opts.Memory.(memory.Archiver)
		if !ok {
			d.reply(msg, "Memory sleep is not available.")
			return
		}
		opts := d.opts.SleepOptions
		if opts.Now.IsZero() {
			opts.Now = time.Now()
		}
		if opts.Trigger == "" {
			opts.Trigger = "command"
		}
		if opts.ActiveSessions == nil && d.opts.Store != nil {
			if active, err := d.opts.Store.ActiveSessionIDs(ctx); err == nil {
				opts.ActiveSessions = active
			}
		}
		report, err := arch.Sleep(ctx, opts)
		if err != nil {
			d.reply(msg, "Memory sleep failed: "+err.Error())
			return
		}
		d.reply(msg, fmt.Sprintf("Memory sleep complete: examined %d, archived exact %d, expired %d, orphan %d, similarity %d, purged %d",
			report.Examined, report.ArchivedExact, report.ArchivedExpired, report.ArchivedOrphan, report.ArchivedSimilarity, report.ArchivedPurged))

	default:
		d.reply(msg, "Usage: /memory [stats|list|search <q>|archive|restore <id>|sleep]")
	}
}

func (d *Dispatcher) cmdStatus(w *sessionWorker, msg bus.InboundMessage) {
	pid, modelName := w.session.Model()
	var sb strings.Builder
	fmt.Fprintf(&sb, "Session: %s\n", w.session.SessionID())
	fmt.Fprintf(&sb, "Model: %s/%s\n", pid, modelName)
	fmt.Fprintf(&sb, "Messages in context: %d\n", len(w.session.Messages()))
	if d.opts.Memory != nil {
		if n, err := d.opts.Memory.Count(context.Background()); err == nil {
			fmt.Fprintf(&sb, "Memories: %d\n", n)
		}
	}
	d.reply(msg, strings.TrimRight(sb.String(), "\n"))
}

func (d *Dispatcher) cmdSkills(msg bus.InboundMessage) {
	if d.opts.Prompt == nil {
		d.reply(msg, "Prompt engine is not configured.")
		return
	}
	skills := d.opts.Prompt.Skills()
	if len(skills) == 0 {
		d.reply(msg, "No skills found. Add SKILL.md files under ~/.nene/skills/<name>/ or .nene/skills/<name>/.")
		return
	}
	var sb strings.Builder
	sb.WriteString("Available skills:\n")
	for _, s := range skills {
		fmt.Fprintf(&sb, "- %s: %s\n  %s\n", s.Name, s.Description, s.Location)
	}
	sb.WriteString("\nUse @skill:<name> in a message to inline a skill.")
	d.reply(msg, strings.TrimRight(sb.String(), "\n"))
}

func (d *Dispatcher) cmdTemplates(msg bus.InboundMessage) {
	if d.opts.Prompt == nil {
		d.reply(msg, "Prompt engine is not configured.")
		return
	}
	templates := d.opts.Prompt.Templates()
	if len(templates) == 0 {
		d.reply(msg, "No prompt templates found. Add .md files under ~/.nene/prompts/ or .nene/prompts/.")
		return
	}
	var sb strings.Builder
	sb.WriteString("Prompt templates:\n")
	for _, t := range templates {
		fmt.Fprintf(&sb, "/%s", t.Name)
		if t.ArgumentHint != "" {
			fmt.Fprintf(&sb, " %s", t.ArgumentHint)
		}
		fmt.Fprintf(&sb, " — %s\n", t.Description)
	}
	d.reply(msg, strings.TrimRight(sb.String(), "\n"))
}

func atoiSafe(s string) int {
	n := 0
	if s == "" {
		return 0
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}
