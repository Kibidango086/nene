// Package kernel is the small WebAssembly micro operating system runtime
// environment that hosts the Nene personal agent.
// that runs the nene-agent, its virtual filesystem, memory, sessions,
// network bridge and channels.
package kernel

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nene-agent/nene/config"
	"github.com/nene-agent/nene/pkg/agent"
	"github.com/nene-agent/nene/pkg/bus"
	"github.com/nene-agent/nene/pkg/memory"
	"github.com/nene-agent/nene/pkg/model"
	"github.com/nene-agent/nene/pkg/model/anthropic"
	"github.com/nene-agent/nene/pkg/model/azure"
	"github.com/nene-agent/nene/pkg/model/echo"
	"github.com/nene-agent/nene/pkg/model/openai"
	"github.com/nene-agent/nene/pkg/prompt"
	"github.com/nene-agent/nene/pkg/scheduler"
	"github.com/nene-agent/nene/pkg/sessions"
	"github.com/nene-agent/nene/pkg/telegram"
	"github.com/nene-agent/nene/pkg/tool"
	"github.com/nene-agent/nene/pkg/vfs"
)

func detectImageMime(path string, data []byte) string {
	if len(data) > 0 {
		mime := strings.ToLower(strings.Split(http.DetectContentType(data), ";")[0])
		switch mime {
		case "image/jpeg", "image/png", "image/gif", "image/webp":
			return mime
		}
	}
	ext := strings.ToLower(path)
	switch {
	case strings.HasSuffix(ext, ".png"):
		return "image/png"
	case strings.HasSuffix(ext, ".jpg"), strings.HasSuffix(ext, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(ext, ".webp"):
		return "image/webp"
	case strings.HasSuffix(ext, ".gif"):
		return "image/gif"
	case strings.HasSuffix(ext, ".svg"):
		return "image/svg+xml"
	}
	if len(data) > 0 {
		return http.DetectContentType(data)
	}
	return "application/octet-stream"
}

const (
	WorkspaceDir = "/workspace"
	OSChatKey    = "os:local"
	Version      = "2.0.0-wasm"
)

type Kernel struct {
	fs       *vfs.FS
	cfg      *config.Config
	store    *memory.Store
	sessions *sessions.Store
	bus      *bus.MessageBus
	logs     *logHub
	logger   *slog.Logger
	emit     func(event string, payload any)

	ctx context.Context

	mu          sync.Mutex
	runCancel   context.CancelFunc
	runWG       sync.WaitGroup
	dispatcher  *agent.Dispatcher
	telegram    *telegram.TelegramChannel
	telegramRun bool
	sched       *scheduler.Scheduler
	started     bool
}

// Boot initializes the OS on fs and starts the agent runtime.
func Boot(ctx context.Context, fs *vfs.FS, emit func(string, any)) (*Kernel, error) {
	if emit == nil {
		emit = func(string, any) {}
	}
	loadHostConfigKey()
	for _, dir := range []string{"/etc", "/workspace", "/home", "/var", "/var/memory", "/var/sessions", "/prompts", "/skills"} {
		_ = fs.MkdirAll(dir)
	}
	if !fs.Exists(config.ConfigPath) {
		if err := config.Save(fs, config.Default()); err != nil {
			return nil, fmt.Errorf("write default config: %w", err)
		}
	}
	cfg, err := config.Load(fs)
	if err != nil {
		return nil, err
	}
	if config.EncryptionEnabled() {
		// Migrate a legacy plaintext config to encrypted storage.
		if err := config.Save(fs, cfg); err != nil {
			return nil, fmt.Errorf("encrypt config: %w", err)
		}
	}
	memStore, err := memory.NewStore(fs)
	if err != nil {
		return nil, err
	}
	sessStore, err := sessions.NewStore(fs)
	if err != nil {
		return nil, err
	}

	hub := newLogHub(cfg.LogLevel, emit)
	logger := slog.New(hub)
	slog.SetDefault(logger)

	k := &Kernel{
		fs:       fs,
		cfg:      cfg,
		store:    memStore,
		sessions: sessStore,
		bus:      bus.NewMessageBus(),
		logs:     hub,
		logger:   logger,
		emit:     emit,
		ctx:      ctx,
	}
	emit("boot", map[string]any{"stage": "kernel", "version": Version})
	if err := k.startRuntime(); err != nil {
		return nil, err
	}
	k.started = true
	logger.Info("Nene booted", "version", Version, "provider", cfg.DefaultProvider, "model", cfg.DefaultModel)
	emit("ready", k.infoMap())
	return k, nil
}

func (k *Kernel) FS() *vfs.FS               { return k.fs }
func (k *Kernel) Memory() *memory.Store     { return k.store }
func (k *Kernel) Sessions() *sessions.Store { return k.sessions }

// ---- runtime ----

func (k *Kernel) startRuntime() error {
	k.mu.Lock()
	cfg := k.cfg
	k.mu.Unlock()

	sched := scheduler.New(k.fs, k.emit)
	k.mu.Lock()
	k.sched = sched
	k.mu.Unlock()
	engine := prompt.New(k.fs, WorkspaceDir, cfg.Agent.AgentsFiles)
	resolver := resolverFor(cfg)
	disabled := map[string]bool{}
	for _, name := range cfg.Tools.Disabled {
		disabled[strings.ToLower(strings.TrimSpace(name))] = true
	}
	var memIface memory.Memory
	if cfg.Memory.Enabled {
		memIface = k.store
	}

	opts := agent.DispatcherOptions{
		Builder:         k.makeBuilder(cfg, engine, memIface, resolver, disabled),
		Store:           k.sessions,
		Memory:          memIface,
		Prompt:          engine,
		ResolveProvider: resolver,
		ModelCatalog:    modelCatalog(cfg),
		DefaultProvider: cfg.DefaultProvider,
		DefaultModel:    cfg.DefaultModel,
		SleepOptions:    sleepOptions(cfg, "command", nil),
		Logger:          k.logger,
	}
	if cfg.Memory.Enabled && cfg.Memory.AutoExtract {
		if extractProvider, _, extractModel, err := resolver(cfg.DefaultProvider, cfg.DefaultModel); err == nil {
			extractor := &memory.Extractor{Provider: extractProvider, Model: extractModel}
			ttlDays := cfg.Memory.Sleep.TemporaryTTLDays
			opts.OnTurnComplete = func(ctx context.Context, sessionID, userID, username, transcript string) {
				ops, err := extractor.Extract(ctx, transcript)
				if err != nil {
					k.logger.Warn("memory extraction failed", "err", err)
					return
				}
				if len(ops) == 0 {
					return
				}
				created, deleted, err := memory.ApplyExtracted(ctx, k.store, memory.Scope{UserID: userID, Username: username}, ops, memory.ApplyOptions{TTLDays: ttlDays})
				if err != nil {
					k.logger.Warn("apply extracted memories failed", "err", err)
					return
				}
				if len(created) > 0 || len(deleted) > 0 {
					k.logger.Info("memories updated after turn", "created", len(created), "deleted", len(deleted), "session", sessionID)
					k.emit("memory-updated", map[string]any{"created": len(created), "deleted": len(deleted)})
				}
			}
		}
	}

	dispatcher := agent.NewDispatcherWithOptions(k.bus, opts, nil)

	runCtx, cancel := context.WithCancel(k.ctx)
	var tg *telegram.TelegramChannel
	var tgRun bool
	if strings.TrimSpace(cfg.Telegram.Token) != "" {
		ch, err := telegram.NewTelegramChannel(telegram.TelegramConfig{
			Token:        cfg.Telegram.Token,
			AllowFrom:    cfg.Telegram.AllowFrom,
			StreamMode:   cfg.Telegram.StreamMode,
			ManualStream: true,
			ReadFile:     func(path string) (string, error) { return k.fs.ReadString(path) },
			WriteFile:    func(path string, data []byte) error { return k.fs.WriteFile(path, data) },
		}, k.bus)
		if err != nil {
			k.logger.Warn("telegram channel init failed", "err", err)
		} else if err := ch.Start(runCtx); err != nil {
			k.logger.Warn("telegram channel start failed", "err", err)
		} else {
			tg = ch
			tgRun = true
		}
	}

	k.mu.Lock()
	if k.runCancel != nil {
		k.runCancel()
	}
	k.runCancel = cancel
	k.dispatcher = dispatcher
	k.telegram = tg
	k.telegramRun = tgRun
	k.mu.Unlock()

	k.runWG.Add(5)
	go func() { defer k.runWG.Done(); dispatcher.Run(runCtx) }()
	go func() { defer k.runWG.Done(); k.streamLoop(runCtx) }()
	go func() { defer k.runWG.Done(); k.outboundLoop(runCtx) }()
	go func() { defer k.runWG.Done(); k.sleepLoop(runCtx, cfg) }()
	go func() { defer k.runWG.Done(); sched.Run(runCtx) }()
	k.emit("runtime", map[string]any{"telegram": tgRun, "model": cfg.DefaultModel, "provider": cfg.DefaultProvider})
	return nil
}

// stopRuntime cancels the running loops and waits for them to finish so a
// reset or restart cannot race with background memory persistence.
func (k *Kernel) stopRuntime() {
	k.mu.Lock()
	cancel := k.runCancel
	ch := k.telegram
	k.runCancel = nil
	k.telegram = nil
	k.telegramRun = false
	k.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if ch != nil {
		_ = ch.Stop(context.Background())
	}
	k.runWG.Wait()
}

// RestartRuntime reloads config-dependent services (called after saving config).
func (k *Kernel) RestartRuntime() error {
	k.stopRuntime()
	return k.startRuntime()
}

func (k *Kernel) streamLoop(ctx context.Context) {
	for {
		msg, ok := k.bus.SubscribeStream(ctx)
		if !ok {
			return
		}
		k.emit("stream", map[string]any{
			"type":         string(msg.Type),
			"channel":      msg.Channel,
			"chat_id":      msg.ChatID,
			"session_key":  msg.SessionKey,
			"content":      msg.Content,
			"delta":        msg.Delta,
			"tool_name":    msg.ToolName,
			"tool_args":    msg.ToolArgs,
			"tool_result":  msg.ToolResult,
			"tool_call_id": msg.ToolCallID,
			"error":        msg.Error,
			"iteration":    msg.Iteration,
		})
		k.mu.Lock()
		ch := k.telegram
		k.mu.Unlock()
		if ch != nil && msg.Channel == "telegram" {
			ch.HandleStreamMessage(ctx, msg)
		}
	}
}

func (k *Kernel) outboundLoop(ctx context.Context) {
	for {
		msg, ok := k.bus.SubscribeOutbound(ctx)
		if !ok {
			return
		}
		k.emit("outbound", map[string]any{
			"channel": msg.Channel,
			"chat_id": msg.ChatID,
			"content": msg.Content,
		})
		if msg.Channel == "telegram" {
			k.mu.Lock()
			ch := k.telegram
			k.mu.Unlock()
			if ch != nil {
				if err := ch.Send(ctx, msg); err != nil {
					k.logger.Warn("send telegram message failed", "err", err)
				}
			}
		}
	}
}

func (k *Kernel) sleepLoop(ctx context.Context, cfg *config.Config) {
	if !cfg.Memory.Enabled || !cfg.Memory.Sleep.Enabled {
		return
	}
	run := func(trigger string) {
		active := map[string]bool{}
		if ids, err := k.sessions.ActiveSessionIDs(ctx); err == nil {
			active = ids
		}
		opts := sleepOptions(cfg, trigger, active)
		report, err := k.store.Sleep(ctx, opts)
		if err != nil {
			k.logger.Warn("memory sleep failed", "trigger", trigger, "err", err)
			return
		}
		k.logger.Info("memory sleep complete", "trigger", trigger, "examined", report.Examined,
			"archived_exact", report.ArchivedExact, "archived_expired", report.ArchivedExpired,
			"archived_orphan", report.ArchivedOrphan, "archived_similarity", report.ArchivedSimilarity)
		k.emit("memory-updated", report)
	}
	if runs, err := k.store.SleepRuns(ctx, 1); err == nil && len(runs) == 0 {
		run("startup")
	}
	interval := time.Duration(cfg.Memory.Sleep.IntervalHours) * time.Hour
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			run("scheduled")
		}
	}
}

func sleepOptions(cfg *config.Config, trigger string, active map[string]bool) memory.SleepOptions {
	return memory.SleepOptions{
		Now:                  time.Now(),
		TemporaryTTLDays:     cfg.Memory.Sleep.TemporaryTTLDays,
		ArchiveRetentionDays: cfg.Memory.Sleep.ArchiveRetentionDays,
		SimilarityThreshold:  cfg.Memory.Sleep.SimilarityThreshold,
		ActiveSessions:       active,
		Trigger:              trigger,
	}
}

// ---- providers ----

func resolverFor(cfg *config.Config) agent.ProviderResolver {
	return func(providerID, modelSpec string) (model.Provider, string, string, error) {
		var p config.ProviderConfig
		var modelName string
		if providerID != "" {
			pp := cfg.ProviderByID(providerID)
			if pp == nil {
				return nil, "", "", fmt.Errorf("unknown provider %q", providerID)
			}
			p = *pp
			modelName = modelSpec
			if modelName == "" {
				modelName = p.Model
			}
		} else {
			var err error
			p, modelName, err = cfg.ResolveModel(modelSpec)
			if err != nil {
				return nil, "", "", err
			}
		}
		prov, err := newProvider(p, modelName)
		if err != nil {
			return nil, "", "", err
		}
		return prov, p.ID, modelName, nil
	}
}

func newProvider(p config.ProviderConfig, modelName string) (model.Provider, error) {
	if modelName == "" {
		modelName = p.Model
	}
	timeout := time.Duration(p.Timeout) * time.Second
	switch strings.ToLower(strings.TrimSpace(p.Type)) {
	case "echo":
		return echo.NewProvider(), nil
	case "", "openai", "openai-compatible":
		return openai.NewProvider(openai.Config{
			APIKey:    p.APIKey,
			BaseURL:   p.BaseURL,
			Model:     modelName,
			Timeout:   timeout,
			MaxTokens: p.MaxTokens,
		}), nil
	case "anthropic":
		return anthropic.NewProvider(anthropic.Config{
			APIKey:    p.APIKey,
			BaseURL:   p.BaseURL,
			Model:     modelName,
			Timeout:   timeout,
			MaxTokens: p.MaxTokens,
		}), nil
	case "azure":
		deployment := p.Deployment
		if deployment == "" {
			deployment = modelName
		}
		return azure.NewProvider(azure.Config{
			APIKey:     p.APIKey,
			BaseURL:    p.BaseURL,
			APIVersion: p.APIVersion,
			Deployment: deployment,
			Model:      modelName,
			Timeout:    timeout,
			MaxTokens:  p.MaxTokens,
		}), nil
	default:
		return nil, fmt.Errorf("unsupported provider type %q", p.Type)
	}
}

func modelCatalog(cfg *config.Config) func() string {
	return func() string {
		var sb strings.Builder
		sb.WriteString("Configured providers:\n")
		for _, p := range cfg.Providers {
			fmt.Fprintf(&sb, "- %s (%s): %s\n", p.ID, p.Type, strings.Join(p.Models, ", "))
		}
		return strings.TrimRight(sb.String(), "\n")
	}
}

// ---- tools & session builder ----

func (k *Kernel) makeBuilder(cfg *config.Config, engine *prompt.Engine, mem memory.Memory, resolver agent.ProviderResolver, disabled map[string]bool) agent.SessionBuilder {
	return func(spec agent.SessionSpec) *agent.Session {
		prov, pid, modelName, err := resolver(spec.ProviderID, spec.Model)
		if err != nil {
			k.logger.Warn("resolve provider failed, using default", "provider", spec.ProviderID, "model", spec.Model, "err", err)
			prov, pid, modelName, err = resolver("", "")
			if err != nil {
				k.logger.Error("default provider failed", "err", err)
			}
		}
		tools := k.buildTools(cfg, prov, modelName, mem, disabled)
		var visionProv model.Provider
		var visionProviderID, visionModelName string
		if cfg.Vision.Enabled && strings.TrimSpace(cfg.Vision.Model) != "" {
			vid := strings.TrimSpace(cfg.Vision.Provider)
			vmodel := strings.TrimSpace(cfg.Vision.Model)
			if vp, vpid, vm, verr := resolver(vid, vmodel); verr == nil && vp != nil {
				visionProv, visionProviderID, visionModelName = vp, vpid, vm
			} else if verr != nil {
				k.logger.Warn("resolve vision fallback model failed", "provider", vid, "model", vmodel, "err", verr)
			}
		}
		return agent.NewSession(prov,
			agent.WithProviderID(pid),
			agent.WithModelName(modelName),
			agent.WithSystemPrompt(cfg.Agent.SystemPrompt),
			agent.WithPromptSections(engine.SystemSections()),
			agent.WithMessageBus(k.bus),
			agent.WithToolManager(tools),
			agent.WithMemory(mem),
			agent.WithAutoRetrieve(cfg.Memory.AutoRetrieve),
			agent.WithSessionStore(k.sessions, spec.SessionID),
			agent.WithHistory(spec.History),
			agent.WithVisionFallback(visionProv, visionProviderID, visionModelName),
			agent.WithMediaLoader(func(path string) (string, error) {
				data, err := k.fs.ReadFile(path)
				if err != nil {
					return "", err
				}
				return "data:" + detectImageMime(path, data) + ";base64," + base64.StdEncoding.EncodeToString(data), nil
			}),
			agent.WithMaxIterations(cfg.Agent.MaxIterations),
			agent.WithCompaction(cfg.Agent.CompactThreshold, cfg.Agent.CompactKeepRecent),
		)
	}
}

func (k *Kernel) buildTools(cfg *config.Config, provider model.Provider, modelName string, mem memory.Memory, disabled map[string]bool) *tool.Manager {
	mgr := tool.NewManager()
	mgr.SetSanitizer(func(name string, r tool.Result) tool.Result {
		return tool.SanitizeResult(k.fs, name, r)
	})
	add := func(m *tool.Manager, t tool.Tool) {
		if disabled[strings.ToLower(t.Name())] {
			return
		}
		m.Register(t)
	}
	add(mgr, tool.NewShellTool(k.fs))
	add(mgr, tool.NewReadFileTool(k.fs, WorkspaceDir))
	add(mgr, tool.NewWriteFileTool(k.fs, WorkspaceDir))
	add(mgr, tool.NewListFilesTool(k.fs, WorkspaceDir))
	add(mgr, tool.NewWebSearchTool())
	add(mgr, tool.NewWebFetchTool())
	add(mgr, tool.NewThinkTool())
	if mem != nil {
		add(mgr, tool.NewMemoryStoreTool(mem))
		add(mgr, tool.NewMemoryRecallTool(mem))
		add(mgr, tool.NewMemoryForgetTool(mem))
		if st, ok := mem.(*memory.Store); ok {
			add(mgr, tool.NewMemoryNoteTool(st.Files()))
		}
	}
	msgTool := tool.NewMessageTool()
	msgTool.SetBus(k.bus)
	add(mgr, msgTool)
	add(mgr, tool.NewHistorySearchTool(k.sessions))
	add(mgr, tool.NewHistoryReadTool(k.sessions))
	if k.sched != nil {
		add(mgr, tool.NewScheduleTool(k.sched))
	}
	add(mgr, tool.NewNotifyTool(func(title, body string) error {
		k.emit("notification", map[string]any{"title": title, "body": body, "kind": "notify"})
		return nil
	}))

	// Subagents get a restricted toolset (no memory/message/history/spawn).
	sub := tool.NewManager()
	sub.SetSanitizer(func(name string, r tool.Result) tool.Result {
		return tool.SanitizeResult(k.fs, name, r)
	})
	add(sub, tool.NewShellTool(k.fs))
	add(sub, tool.NewReadFileTool(k.fs, WorkspaceDir))
	add(sub, tool.NewWriteFileTool(k.fs, WorkspaceDir))
	add(sub, tool.NewListFilesTool(k.fs, WorkspaceDir))
	add(sub, tool.NewWebSearchTool())
	add(sub, tool.NewWebFetchTool())
	add(sub, tool.NewThinkTool())
	subMgr := tool.NewSubagentManager(provider, modelName, cfg.Agent.SystemPrompt, sub)
	if !disabled["spawn"] {
		mgr.Register(tool.NewSpawnTool(subMgr))
	}
	return mgr
}

// ---- OS APIs ----

func (k *Kernel) ConfigJSON() (string, error) {
	k.mu.Lock()
	cfg := k.cfg
	k.mu.Unlock()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// SaveConfigJSON parses, validates, persists and applies a new configuration.
func (k *Kernel) SaveConfigJSON(data string) error {
	cfg := config.Default()
	if err := json.Unmarshal([]byte(data), cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	if err := config.Save(k.fs, cfg); err != nil {
		return err
	}
	k.mu.Lock()
	k.cfg = cfg
	k.mu.Unlock()
	if err := k.sessions.FollowDefaultModel(context.Background(), cfg.DefaultProvider, cfg.DefaultModel); err != nil {
		k.logger.Warn("update session default model failed", "err", err)
	}
	k.emit("config", cfg)
	return k.RestartRuntime()
}

// SendMessage sends a message to the OS chat (commands such as /new work too).
func (k *Kernel) SendMessage(text string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("message is empty")
	}
	k.bus.PublishInbound(bus.InboundMessage{
		Channel:    "os",
		SenderID:   "os-user",
		ChatID:     "local",
		SessionKey: OSChatKey,
		Content:    text,
		StreamMode: true,
		Metadata: map[string]string{
			"user_id":  "os-user",
			"username": "owner",
		},
	})
	return nil
}

// Command sends a slash command (or any message) to the OS chat.
func (k *Kernel) Command(text string) error { return k.SendMessage(text) }

type chatState struct {
	Session  *sessions.Session   `json:"session"`
	Messages []*sessions.Message `json:"messages"`
	Model    string              `json:"model"`
	Provider string              `json:"provider"`
}

func (k *Kernel) ChatStateJSON() (string, error) {
	ctx := context.Background()
	row, err := k.sessions.LatestSession(ctx, OSChatKey)
	if err != nil {
		return "", err
	}
	state := chatState{Model: k.cfg.DefaultModel, Provider: k.cfg.DefaultProvider, Messages: []*sessions.Message{}}
	if row != nil {
		state.Session = row
		if row.ModelLocked {
			if row.Model != "" {
				state.Model = row.Model
			}
			if row.Provider != "" {
				state.Provider = row.Provider
			}
		}
		msgs, err := k.sessions.AllMessages(ctx, row.ID)
		if err != nil {
			return "", err
		}
		if msgs != nil {
			state.Messages = msgs
		}
	}
	data, err := json.Marshal(state)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (k *Kernel) SessionsJSON() (string, error) {
	rows, err := k.sessions.ListSessions(context.Background(), OSChatKey, 100)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (k *Kernel) ArchiveSession(id string) error {
	if err := k.sessions.ArchiveSession(context.Background(), id); err != nil {
		return err
	}
	k.emit("sessions-updated", map[string]any{"id": id, "archived": true})
	return nil
}

func (k *Kernel) UnarchiveSession(id string) error {
	if err := k.sessions.UnarchiveSession(context.Background(), id); err != nil {
		return err
	}
	k.emit("sessions-updated", map[string]any{"id": id, "archived": false})
	return nil
}

// ResetTelegramContext archives all active Telegram sessions and resets the
// in-memory Telegram workers and stream state so the next message starts fresh.
func (k *Kernel) ResetTelegramContext() error {
	k.mu.Lock()
	d := k.dispatcher
	tg := k.telegram
	k.mu.Unlock()
	if tg != nil {
		tg.ResetContext()
	}
	if d != nil {
		if _, err := d.ResetChannel(context.Background(), "telegram"); err != nil {
			return err
		}
	} else if k.sessions != nil {
		if _, err := k.sessions.ArchiveSessionsByChannel(context.Background(), "telegram"); err != nil {
			return err
		}
	}
	k.emit("sessions-updated", map[string]any{"channel": "telegram", "reset": true})
	return nil
}

func (k *Kernel) NewSession() error { return k.SendMessage("/new") }
func (k *Kernel) ResumeSession(arg string) error {
	return k.SendMessage("/resume " + arg)
}

func (k *Kernel) MemoryStatsJSON() (string, error) {
	st, err := k.store.Stats(context.Background())
	if err != nil {
		return "", err
	}
	data, _ := json.Marshal(st)
	return string(data), nil
}

func (k *Kernel) MemoryListJSON(limit int) (string, error) {
	entries, err := k.store.List(context.Background(), &memory.ListRequest{Limit: limit})
	if err != nil {
		return "", err
	}
	if entries == nil {
		entries = []*memory.Entry{}
	}
	data, _ := json.Marshal(entries)
	return string(data), nil
}

func (k *Kernel) MemorySearchJSON(query string, limit int) (string, error) {
	entries, err := k.store.Recall(context.Background(), &memory.RecallRequest{Query: query, Limit: limit})
	if err != nil {
		return "", err
	}
	if entries == nil {
		entries = []*memory.Entry{}
	}
	data, _ := json.Marshal(entries)
	return string(data), nil
}

func (k *Kernel) MemoryArchiveJSON(limit int) (string, error) {
	entries, err := k.store.ListArchive(context.Background(), limit)
	if err != nil {
		return "", err
	}
	if entries == nil {
		entries = []*memory.ArchiveEntry{}
	}
	data, _ := json.Marshal(entries)
	return string(data), nil
}

func (k *Kernel) MemoryAdd(content, durability string) error {
	_, err := k.store.Store(context.Background(), &memory.StoreRequest{
		Content:    content,
		Category:   memory.CategoryCore,
		Durability: memory.ParseDurability(durability),
		UserID:     "os-user",
		Source:     "os-ui",
	})
	if err == nil {
		k.emit("memory-updated", map[string]any{"added": true})
	}
	return err
}

func (k *Kernel) MemoryForget(id string) error {
	ok, err := k.store.Forget(context.Background(), id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("memory not found: %s", id)
	}
	k.emit("memory-updated", map[string]any{"forgotten": id})
	return nil
}

func (k *Kernel) MemoryRestore(id string) error {
	_, err := k.store.Restore(context.Background(), id)
	if err == nil {
		k.emit("memory-updated", map[string]any{"restored": id})
	}
	return err
}

func (k *Kernel) MemorySleepJSON() (string, error) {
	ctx := context.Background()
	active, _ := k.sessions.ActiveSessionIDs(ctx)
	opts := sleepOptions(k.cfg, "os-ui", active)
	report, err := k.store.Sleep(ctx, opts)
	if err != nil {
		return "", err
	}
	k.emit("memory-updated", report)
	data, _ := json.Marshal(report)
	return string(data), nil
}

type memoryFilesInfo struct {
	Root     string   `json:"root"`
	LongTerm string   `json:"long_term"`
	Notes    []string `json:"notes"`
	People   []string `json:"people"`
}

func (k *Kernel) MemoryFilesJSON() (string, error) {
	files := k.store.Files()
	info := memoryFilesInfo{
		Root:     files.Root(),
		LongTerm: files.MemoryPath(),
		Notes:    files.ListNotes(),
		People:   files.ListPeople(),
	}
	if info.Notes == nil {
		info.Notes = []string{}
	}
	if info.People == nil {
		info.People = []string{}
	}
	data, _ := json.Marshal(info)
	return string(data), nil
}

// ---- filesystem APIs ----

func (k *Kernel) FilesListJSON(path string) (string, error) {
	entries, err := k.fs.ReadDir(path)
	if err != nil {
		return "", err
	}
	if entries == nil {
		entries = []vfs.Entry{}
	}
	data, _ := json.Marshal(entries)
	return string(data), nil
}

func (k *Kernel) FileRead(path string) (string, error) {
	return k.fs.ReadString(path)
}

func (k *Kernel) FileWrite(path, content string) error {
	return k.fs.WriteString(path, content)
}

func (k *Kernel) FileDelete(path string) error {
	return k.fs.Delete(path)
}

func (k *Kernel) FileRename(oldPath, newPath string) error {
	return k.fs.Rename(oldPath, newPath)
}

func (k *Kernel) FileMkdir(path string) error {
	return k.fs.MkdirAll(path)
}

func (k *Kernel) LogsJSON() (string, error) {
	entries := k.logs.Entries()
	if entries == nil {
		entries = []LogEntry{}
	}
	data, _ := json.Marshal(entries)
	return string(data), nil
}

func (k *Kernel) ExportChat() (string, error) {
	ctx := context.Background()
	row, err := k.sessions.LatestSession(ctx, OSChatKey)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	sb.WriteString("# Nene conversation\n\n")
	if row == nil {
		return sb.String(), nil
	}
	fmt.Fprintf(&sb, "Session: `%s`\n\n", row.ID)
	if row.Title != "" {
		fmt.Fprintf(&sb, "Title: %s\n\n", row.Title)
	}
	msgs, err := k.sessions.AllMessages(ctx, row.ID)
	if err != nil {
		return "", err
	}
	for _, m := range msgs {
		switch m.Role {
		case "summary":
			fmt.Fprintf(&sb, "## Summary\n\n%s\n\n", m.Content)
		case "tool":
			fmt.Fprintf(&sb, "> tool `%s`: %s\n\n", m.ToolName, m.Content)
		default:
			fmt.Fprintf(&sb, "## %s\n\n%s\n\n", m.Role, m.Content)
		}
		for _, tc := range m.ToolCalls {
			fmt.Fprintf(&sb, "_tool call: %s %s_\n\n", tc.Function.Name, tc.Function.Arguments)
		}
	}
	return sb.String(), nil
}

func (k *Kernel) infoMap() map[string]any {
	k.mu.Lock()
	cfg := k.cfg
	tgRun := k.telegramRun
	k.mu.Unlock()
	total, _ := k.store.Count(context.Background())
	sess, _ := k.sessions.ListAllSessions(context.Background(), 1000)
	return map[string]any{
		"name":                "Nene",
		"theme":               cfg.UI.Theme,
		"version":             Version,
		"config_path":         config.ConfigPath,
		"files":               len(k.fs.Walk("/")),
		"memories":            total,
		"sessions":            len(sess),
		"provider":            cfg.DefaultProvider,
		"model":               cfg.DefaultModel,
		"telegram":            tgRun,
		"telegram_configured": strings.TrimSpace(cfg.Telegram.Token) != "",
	}
}

func (k *Kernel) OSInfoJSON() (string, error) {
	data, _ := json.Marshal(k.infoMap())
	return string(data), nil
}

func (k *Kernel) ModelCatalog() string {
	k.mu.Lock()
	cfg := k.cfg
	k.mu.Unlock()
	return modelCatalog(cfg)()
}

func (k *Kernel) TelegramStatusJSON() (string, error) {
	k.mu.Lock()
	cfg := k.cfg
	run := k.telegramRun
	k.mu.Unlock()
	data, _ := json.Marshal(map[string]any{
		"configured": strings.TrimSpace(cfg.Telegram.Token) != "",
		"running":    run,
	})
	return string(data), nil
}

// FactoryReset wipes the virtual filesystem and reboots the OS state.
func (k *Kernel) FactoryReset() error {
	k.stopRuntime()
	paths := k.fs.Walk("/")
	for _, p := range paths {
		_ = k.fs.Delete(p)
	}
	_ = config.Save(k.fs, config.Default())
	cfg, err := config.Load(k.fs)
	if err != nil {
		return err
	}
	memStore, err := memory.NewStore(k.fs)
	if err != nil {
		return err
	}
	sessStore, err := sessions.NewStore(k.fs)
	if err != nil {
		return err
	}
	k.mu.Lock()
	k.cfg = cfg
	k.store = memStore
	k.sessions = sessStore
	k.mu.Unlock()
	return k.RestartRuntime()
}

// SortedMemoryCategories is used by tests/UI helpers.
func SortedMemoryCategories(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
