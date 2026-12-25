package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/nene-agent/nene/pkg/bus"
	"github.com/nene-agent/nene/pkg/memory"
	"github.com/nene-agent/nene/pkg/model"
	"github.com/nene-agent/nene/pkg/sessions"
	"github.com/nene-agent/nene/pkg/tool"
)

type Session struct {
	modelName  string
	providerID string
	provider   model.Provider
	toolMgr    *tool.Manager
	bus        *bus.MessageBus

	mem              memory.Memory
	store            *sessions.Store
	sessionID        string
	userID           string
	username         string
	channel          string
	chatID           string
	systemPrompt     string
	promptSections   string
	autoRetrieve     bool
	mediaLoader      func(path string) (string, error)
	mediaCache       map[string]string
	visionProvider   model.Provider
	visionProviderID string
	visionModel      string
	visionCache      map[string]string
	maxIterations    int
	compactLimit     int
	compactKeep      int

	mu       sync.Mutex
	messages []model.Message
}

type SessionOption func(*Session)

func WithModelName(name string) SessionOption {
	return func(s *Session) { s.modelName = name }
}

func WithProviderID(id string) SessionOption {
	return func(s *Session) { s.providerID = id }
}

func WithSystemPrompt(prompt string) SessionOption {
	return func(s *Session) { s.systemPrompt = prompt }
}

func WithPromptSections(sections string) SessionOption {
	return func(s *Session) { s.promptSections = sections }
}

func WithMessageBus(b *bus.MessageBus) SessionOption {
	return func(s *Session) { s.bus = b }
}

func WithToolManager(tm *tool.Manager) SessionOption {
	return func(s *Session) { s.toolMgr = tm }
}

func WithTools(tools ...tool.Tool) SessionOption {
	return func(s *Session) {
		for _, t := range tools {
			s.toolMgr.Register(t)
		}
	}
}

func WithMemory(mem memory.Memory) SessionOption {
	return func(s *Session) { s.mem = mem }
}

func WithAutoRetrieve(enabled bool) SessionOption {
	return func(s *Session) { s.autoRetrieve = enabled }
}

func WithSessionStore(store *sessions.Store, sessionID string) SessionOption {
	return func(s *Session) {
		s.store = store
		s.sessionID = sessionID
	}
}

func WithSessionID(id string) SessionOption {
	return func(s *Session) { s.sessionID = id }
}

func WithHistory(msgs []model.Message) SessionOption {
	return func(s *Session) {
		s.messages = make([]model.Message, len(msgs))
		copy(s.messages, msgs)
	}
}

// WithMediaLoader sets a resolver that turns stored image paths into data URLs
// for providers that support vision.
func WithMediaLoader(fn func(path string) (string, error)) SessionOption {
	return func(s *Session) { s.mediaLoader = fn }
}

// WithVisionFallback configures a fallback vision model used to describe
// images when the main model cannot see them (e.g. DeepSeek chat models).
func WithVisionFallback(provider model.Provider, providerID, modelName string) SessionOption {
	return func(s *Session) {
		s.visionProvider = provider
		s.visionProviderID = providerID
		s.visionModel = modelName
	}
}

func WithMaxIterations(n int) SessionOption {
	return func(s *Session) {
		if n > 0 {
			s.maxIterations = n
		}
	}
}

func WithCompaction(threshold, keepRecent int) SessionOption {
	return func(s *Session) {
		if threshold > 0 {
			s.compactLimit = threshold
		}
		if keepRecent >= 0 {
			s.compactKeep = keepRecent
		}
	}
}

func NewSession(provider model.Provider, opts ...SessionOption) *Session {
	s := &Session{
		provider:      provider,
		toolMgr:       tool.NewManager(),
		autoRetrieve:  true,
		maxIterations: 32,
		compactLimit:  120000,
		compactKeep:   6,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *Session) publishStream(stream bool, msg bus.StreamMessage) {
	if stream && s.bus != nil {
		s.bus.PublishStream(msg)
	}
}

func (s *Session) SessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

func (s *Session) Model() (providerID, modelName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.providerID, s.modelName
}

// SetModel switches the provider/model for this session.
func (s *Session) SetModel(provider model.Provider, providerID, modelName string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.provider = provider
	s.providerID = providerID
	s.modelName = modelName
}

func (s *Session) Provider() model.Provider {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.provider
}

func (s *Session) ModelName() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.modelName
}

func (s *Session) fullSystemPrompt() string {
	if s.promptSections == "" {
		return s.systemPrompt
	}
	if s.systemPrompt == "" {
		return s.promptSections
	}
	return s.systemPrompt + "\n\n" + s.promptSections
}

func (s *Session) ensureSystemPromptLocked() {
	sys := s.fullSystemPrompt()
	if sys == "" {
		return
	}
	if len(s.messages) > 0 && s.messages[0].Role == "system" {
		s.messages[0].Content = sys
		return
	}
	s.messages = append([]model.Message{{Role: "system", Content: sys}}, s.messages...)
}

func (s *Session) buildMemoryContext(ctx context.Context, query, userID, username string) string {
	if !s.autoRetrieve || s.mem == nil {
		return ""
	}
	if cp, ok := s.mem.(memory.ContextProvider); ok {
		text, _, err := cp.BuildContext(ctx, memory.ContextRequest{
			Query:     query,
			SessionID: s.sessionID,
			UserID:    userID,
			Username:  username,
			Limit:     5,
		})
		if err != nil {
			slog.Warn("memory context retrieval failed", "err", err)
			return ""
		}
		return text
	}
	return s.recallMemories(ctx, query)
}

func (s *Session) recallMemories(ctx context.Context, query string) string {
	memTool, ok := s.toolMgr.Get("memory_recall")
	if !ok || strings.TrimSpace(query) == "" {
		return ""
	}
	args, err := json.Marshal(map[string]any{"query": query, "limit": 3})
	if err != nil {
		return ""
	}
	result, err := memTool.Execute(ctx, args)
	if err != nil || result.IsError {
		return ""
	}
	return result.Content
}

func estimateChars(messages []model.Message) int {
	total := 0
	for _, m := range messages {
		total += len(m.Content)
		for _, tc := range m.ToolCalls {
			total += len(tc.Function.Arguments) + len(tc.Function.Name)
		}
	}
	return total
}

func (s *Session) saveMessage(ctx context.Context, msg sessions.Message) {
	if s.store == nil || s.sessionID == "" {
		return
	}
	msg.SessionID = s.sessionID
	if _, err := s.store.AddMessage(ctx, &msg); err != nil {
		slog.Warn("persist session message failed", "session", s.sessionID, "err", err)
	}
}

func (s *Session) ProcessMessage(ctx context.Context, msg bus.InboundMessage) error {
	chatID := msg.ChatID
	sessionKey := msg.SessionKey
	stream := msg.StreamMode

	userID := msg.SenderID
	username := ""
	if msg.Metadata != nil {
		if v := msg.Metadata["user_id"]; v != "" {
			userID = v
		}
		if v := msg.Metadata["username"]; v != "" {
			username = v
		}
	}

	// Auto-compaction when the context grows past the configured limit.
	if s.compactLimit > 0 {
		s.mu.Lock()
		size := estimateChars(s.messages)
		s.mu.Unlock()
		if size+len(msg.Content) > s.compactLimit {
			if _, err := s.Compact(ctx, "Automatic compaction: summarize the conversation so work can continue in a fresh context."); err != nil {
				slog.Warn("auto compaction failed", "session", sessionKey, "err", err)
			}
		}
	}

	s.publishStream(stream, bus.StreamMessage{
		Channel:    msg.Channel,
		ChatID:     chatID,
		SessionKey: sessionKey,
		Type:       bus.StreamEventStart,
	})

	memContext := s.buildMemoryContext(ctx, msg.Content, userID, username)
	userContent := msg.Content
	if memContext != "" {
		userContent = fmt.Sprintf("%s\n\n%s", msg.Content, memContext)
	}

	s.mu.Lock()
	s.ensureSystemPromptLocked()
	s.messages = append(s.messages, model.Message{
		Role:    "user",
		Content: userContent,
		Images:  append([]string(nil), msg.Media...),
	})
	s.mu.Unlock()

	// Persist the raw user text (memory context is rebuilt on resume).
	s.saveMessage(ctx, sessions.Message{Role: "user", Content: msg.Content, Images: append([]string(nil), msg.Media...), InContext: true})

	finalText, err := s.processLoop(ctx, msg.Channel, chatID, sessionKey, userID, username, stream)
	if err != nil {
		if stream {
			s.publishStream(stream, bus.StreamMessage{
				Channel:    msg.Channel,
				ChatID:     chatID,
				SessionKey: sessionKey,
				Type:       bus.StreamEventError,
				Content:    err.Error(),
			})
		} else if s.bus != nil {
			s.bus.PublishOutbound(bus.OutboundMessage{
				Channel: msg.Channel,
				ChatID:  chatID,
				Content: fmt.Sprintf("Error: %s", err.Error()),
			})
		}
		return err
	}

	if stream {
		s.publishStream(stream, bus.StreamMessage{
			Channel:    msg.Channel,
			ChatID:     chatID,
			SessionKey: sessionKey,
			Type:       bus.StreamEventFinish,
		})
	} else if s.bus != nil && strings.TrimSpace(finalText) != "" {
		s.bus.PublishOutbound(bus.OutboundMessage{
			Channel: msg.Channel,
			ChatID:  chatID,
			Content: finalText,
		})
	}

	return nil
}

const visionDescribePrompt = `You are an image-understanding assistant. Describe the given image as completely and objectively as possible, so that someone who cannot see it can fully understand and reason about its content.

Rules:
- Transcribe ALL text in the image VERBATIM (UI labels, code, tables, handwriting, captions). Preserve structure: render tables as tables and code as code blocks.
- Describe layout, charts/diagrams, colors, people, objects, and the overall scene.
- Be factual. Do not speculate beyond what is visible. No preamble or filler — output only the description.
- Respond in the same language as the text in the image; if there is little or no text, respond in English.`

func sessionImagesPresent(msgs []model.Message) bool {
	for _, m := range msgs {
		if len(m.Images) > 0 {
			return true
		}
	}
	return false
}

func sessionImageRejection(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "unsupported image") || strings.Contains(msg, "invalid image") ||
		strings.Contains(msg, "image format") || strings.Contains(msg, "image_url") ||
		strings.Contains(msg, "images are not supported") || strings.Contains(msg, "not support image") {
		return true
	}
	// Z.AI style bare code + generic image mention
	return strings.Contains(msg, "1210") && strings.Contains(msg, "image")
}

func (s *Session) mainModelKnownTextOnly() bool {
	modelName := strings.ToLower(strings.TrimSpace(s.modelName))
	providerID := strings.ToLower(strings.TrimSpace(s.providerID))
	return strings.Contains(modelName, "deepseek") || strings.Contains(providerID, "deepseek")
}

func (s *Session) visionFallbackAvailable() bool {
	return s.visionProvider != nil && strings.TrimSpace(s.visionModel) != ""
}

func (s *Session) describeImage(ctx context.Context, dataURL string) (string, error) {
	if s.visionCache == nil {
		s.visionCache = map[string]string{}
	}
	if cached, ok := s.visionCache[dataURL]; ok {
		return cached, nil
	}
	req := &model.Request{
		Model: s.visionModel,
		Messages: []model.Message{{
			Role:    "user",
			Content: "Describe this image in full detail. Transcribe any text verbatim.",
			Images:  []string{dataURL},
		}},
	}
	resp, err := s.visionProvider.Send(ctx, req)
	if err != nil {
		return "", err
	}
	desc := ""
	if resp != nil && len(resp.Choices) > 0 {
		desc = strings.TrimSpace(resp.Choices[0].Message.Content)
	}
	if desc == "" {
		return "", fmt.Errorf("vision model returned an empty description")
	}
	s.visionCache[dataURL] = desc
	return desc, nil
}

// replaceImagesWithVisionDescriptions turns inline image data URLs into text
// descriptions produced by the configured vision fallback model.
func (s *Session) replaceImagesWithVisionDescriptions(ctx context.Context, msgs []model.Message) ([]model.Message, int) {
	out := make([]model.Message, len(msgs))
	copy(out, msgs)
	replaced := 0
	label := s.visionModel
	if s.visionProviderID != "" {
		label = s.visionProviderID + "/" + s.visionModel
	}
	for i := range out {
		if len(out[i].Images) == 0 {
			if out[i].Role == "user" {
				// leave others
			}
			continue
		}
		var textLines []string
		if strings.TrimSpace(out[i].Content) != "" {
			textLines = append(textLines, out[i].Content)
		}
		for _, img := range out[i].Images {
			desc, err := s.describeImage(ctx, img)
			if err != nil || desc == "" {
				textLines = append(textLines, fmt.Sprintf("[Image could not be described by vision model %s: %v]", label, err))
			} else {
				textLines = append(textLines, fmt.Sprintf("[Image content (described by vision model %s):\n%s\n]", label, desc))
			}
			replaced++
		}
		out[i].Content = strings.Join(textLines, "\n\n")
		out[i].Images = nil
	}
	return out, replaced
}

// resolveRequestMessagesLocked copies messages and resolves stored image paths
// to data URLs when a media loader is available.
func (s *Session) resolveRequestMessagesLocked() []model.Message {
	out := make([]model.Message, len(s.messages))
	copy(out, s.messages)
	hasImages := false
	for _, m := range s.messages {
		if len(m.Images) > 0 {
			hasImages = true
			break
		}
	}
	if !hasImages || s.mediaLoader == nil {
		return out
	}
	if s.mediaCache == nil {
		s.mediaCache = map[string]string{}
	}
	for i := range out {
		if len(out[i].Images) == 0 {
			continue
		}
		resolved := make([]string, 0, len(out[i].Images))
		for _, img := range out[i].Images {
			if strings.HasPrefix(img, "data:") {
				resolved = append(resolved, img)
				continue
			}
			if cached, ok := s.mediaCache[img]; ok {
				resolved = append(resolved, cached)
				continue
			}
			if dataURL, err := s.mediaLoader(img); err == nil && dataURL != "" {
				s.mediaCache[img] = dataURL
				resolved = append(resolved, dataURL)
			}
		}
		out[i].Images = resolved
	}
	return out
}

func (s *Session) processLoop(ctx context.Context, channel, chatID, sessionKey, userID, username string, stream bool) (string, error) {
	iteration := 0
	maxIter := s.maxIterations
	if maxIter <= 0 {
		maxIter = 32
	}

	for {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}

		iteration++
		if iteration > maxIter {
			return "", fmt.Errorf("maximum tool iterations (%d) exceeded", maxIter)
		}

		s.mu.Lock()
		provider := s.provider
		modelName := s.modelName
		reqMessages := s.resolveRequestMessagesLocked()
		tools := s.toolMgr.Definitions()
		useVision := s.visionFallbackAvailable() && s.mainModelKnownTextOnly()
		s.mu.Unlock()

		visionApplied := false
		if useVision {
			converted, replaced := s.replaceImagesWithVisionDescriptions(ctx, reqMessages)
			if replaced > 0 {
				reqMessages = converted
				visionApplied = true
			}
		}
		req := &model.Request{
			Model:    modelName,
			Messages: reqMessages,
			Tools:    tools,
		}

		events, err := provider.SendStream(ctx, req)
		if err != nil && !visionApplied && s.visionFallbackAvailable() && sessionImagesPresent(reqMessages) && sessionImageRejection(err) {
			// The main model rejected the image input; fall back to the vision
			// model once and retry the same request with text descriptions.
			converted, replaced := s.replaceImagesWithVisionDescriptions(ctx, reqMessages)
			if replaced > 0 {
				reqMessages = converted
				req.Messages = reqMessages
				events, err = provider.SendStream(ctx, req)
			}
		}
		if err != nil {
			return "", err
		}

		var assistantMsg strings.Builder
		var toolCalls []model.ToolCall
		var finishReason model.FinishReason
		const partID = "main"

		s.publishStream(stream, bus.StreamMessage{
			Channel:    channel,
			ChatID:     chatID,
			SessionKey: sessionKey,
			Type:       bus.StreamEventTextStart,
			Delta:      partID,
		})

		for event := range events {
			if event.Err != nil {
				return "", event.Err
			}
			if event.Delta != "" {
				assistantMsg.WriteString(event.Delta)
				s.publishStream(stream, bus.StreamMessage{
					Channel:    channel,
					ChatID:     chatID,
					SessionKey: sessionKey,
					Type:       bus.StreamEventTextDelta,
					Delta:      partID,
					Content:    event.Delta,
				})
			}
			if event.ToolCall != nil {
				toolCalls = append(toolCalls, *event.ToolCall)
			}
			if event.FinishReason != "" && finishReason == "" {
				finishReason = event.FinishReason
			}
		}

		s.publishStream(stream, bus.StreamMessage{
			Channel:    channel,
			ChatID:     chatID,
			SessionKey: sessionKey,
			Type:       bus.StreamEventTextEnd,
			Delta:      partID,
		})

		s.mu.Lock()
		msg := model.Message{
			Role:    "assistant",
			Content: assistantMsg.String(),
		}
		if len(toolCalls) > 0 {
			msg.ToolCalls = toolCalls
		}
		s.messages = append(s.messages, msg)
		s.mu.Unlock()

		s.saveMessage(ctx, sessions.Message{
			Role:      "assistant",
			Content:   msg.Content,
			ToolCalls: toolCalls,
			InContext: true,
		})

		// Some OpenAI-compatible providers return finish_reason "stop" even
		// when tool_calls are present. Always execute tool calls when present so
		// failures are fed back to the model and the conversation continues.
		if len(toolCalls) > 0 {
			if err := s.executeToolCalls(ctx, channel, chatID, sessionKey, userID, username, iteration, toolCalls, stream); err != nil {
				slog.Warn("tool execution loop error", "session", sessionKey, "err", err)
			}
			continue
		}

		return assistantMsg.String(), nil
	}
}

func (s *Session) executeToolCalls(ctx context.Context, channel, chatID, sessionKey, userID, username string, iteration int, toolCalls []model.ToolCall, stream bool) error {
	for _, tc := range toolCalls {
		var args map[string]interface{}
		if tc.Function.Arguments != "" {
			json.Unmarshal([]byte(tc.Function.Arguments), &args)
		}

		s.publishStream(stream, bus.StreamMessage{
			Channel:    channel,
			ChatID:     chatID,
			SessionKey: sessionKey,
			Type:       bus.StreamEventToolCall,
			ToolName:   tc.Function.Name,
			ToolCallID: tc.ID,
			ToolArgs:   args,
			Iteration:  iteration,
		})

		var argsJSON json.RawMessage
		if tc.Function.Arguments != "" {
			argsJSON = json.RawMessage(tc.Function.Arguments)
		}

		sessionID := s.SessionID()
		var result tool.Result
		var err error
		func() {
			defer func() {
				if r := recover(); r != nil {
					result = tool.ErrorResult(fmt.Sprintf("tool %s panicked: %v", tc.Function.Name, r))
					err = nil
				}
			}()
			result, err = s.toolMgr.ExecuteWithToolContext(ctx, tc.Function.Name, argsJSON, tool.ToolContext{
				Channel:   channel,
				ChatID:    chatID,
				SessionID: sessionID,
				UserID:    userID,
				Username:  username,
			})
		}()
		if err != nil {
			result = tool.ErrorResult(fmt.Sprintf("Error executing tool: %v", err))
		}
		if result.IsError && strings.TrimSpace(result.Content) == "" {
			result.Content = "tool execution failed"
		}

		var content string
		if result.IsError {
			content = fmt.Sprintf("Error: %s", result.Content)
			s.publishStream(stream, bus.StreamMessage{
				Channel:    channel,
				ChatID:     chatID,
				SessionKey: sessionKey,
				Type:       bus.StreamEventToolError,
				ToolCallID: tc.ID,
				ToolName:   tc.Function.Name,
				Error:      result.Content,
			})
		} else {
			content = result.Content
			s.publishStream(stream, bus.StreamMessage{
				Channel:    channel,
				ChatID:     chatID,
				SessionKey: sessionKey,
				Type:       bus.StreamEventToolResult,
				ToolCallID: tc.ID,
				ToolName:   tc.Function.Name,
				ToolResult: result.Content,
			})
		}

		s.mu.Lock()
		s.messages = append(s.messages, model.Message{
			Role:       "tool",
			Content:    content,
			ToolCallID: tc.ID,
			Name:       tc.Function.Name,
		})
		s.mu.Unlock()

		s.saveMessage(ctx, sessions.Message{
			Role:       "tool",
			Content:    content,
			ToolCallID: tc.ID,
			ToolName:   tc.Function.Name,
			InContext:  true,
		})
	}

	return nil
}

// Compact summarizes the active conversation with the model and replaces
// the active context with that summary (full history stays searchable).
func (s *Session) Compact(ctx context.Context, instruction string) (string, error) {
	s.mu.Lock()
	provider := s.provider
	modelName := s.modelName
	msgs := make([]model.Message, len(s.messages))
	copy(msgs, s.messages)
	keep := s.compactKeep
	s.mu.Unlock()

	if provider == nil {
		return "", fmt.Errorf("no provider configured")
	}
	transcript := memory.BuildTranscript(msgs, 120000)
	if strings.TrimSpace(transcript) == "" {
		return "", fmt.Errorf("nothing to compact")
	}
	prompt := "You are compacting a conversation between a user and an AI assistant so work can continue in a fresh context.\n"
	if strings.TrimSpace(instruction) != "" {
		prompt += strings.TrimSpace(instruction) + "\n"
	}
	prompt += "Write a concise but complete summary preserving: the user's goal and current state, decisions made, important facts and preferences about the user, open items, and relevant files or commands. Output only the summary.\n\n## Conversation\n" + transcript

	resp, err := provider.Send(ctx, &model.Request{
		Model:     modelName,
		Messages:  []model.Message{{Role: "user", Content: prompt}},
		MaxTokens: 2048,
	})
	if err != nil {
		return "", err
	}
	if resp == nil || len(resp.Choices) == 0 || strings.TrimSpace(resp.Choices[0].Message.Content) == "" {
		return "", fmt.Errorf("model returned an empty summary")
	}
	summary := strings.TrimSpace(resp.Choices[0].Message.Content)

	if err := s.applyCompaction(ctx, summary, keep); err != nil {
		return "", err
	}
	return summary, nil
}

// Handoff replaces the active context with the given summary text without
// calling the model (Pi Roam's context handoff).
func (s *Session) Handoff(ctx context.Context, summary string) error {
	summary = strings.TrimSpace(summary)
	if summary == "" {
		return fmt.Errorf("handoff text is required")
	}
	s.mu.Lock()
	keep := s.compactKeep
	s.mu.Unlock()
	return s.applyCompaction(ctx, summary, keep)
}

func (s *Session) applyCompaction(ctx context.Context, summary string, keep int) error {
	s.mu.Lock()
	// Conversation messages without the leading system prompt.
	var convo []model.Message
	if len(s.messages) > 0 && s.messages[0].Role == "system" {
		convo = s.messages[1:]
	} else {
		convo = s.messages
	}
	// Drop previous summaries from the conversation before keeping recent
	// messages, so a second compaction replaces the old summary.
	filtered := convo[:0:0]
	for _, m := range convo {
		if m.Role == "user" && strings.HasPrefix(m.Content, "## Conversation Summary\n") {
			continue
		}
		filtered = append(filtered, m)
	}
	convo = filtered
	var kept []model.Message
	if keep > 0 && len(convo) > 0 {
		start := len(convo) - keep
		if start < 0 {
			start = 0
		}
		kept = append(kept, convo[start:]...)
		for len(kept) > 0 && kept[0].Role == "tool" {
			kept = kept[1:]
		}
	}
	newMsgs := make([]model.Message, 0, 2+len(kept))
	if s.fullSystemPrompt() != "" {
		newMsgs = append(newMsgs, model.Message{Role: "system", Content: s.fullSystemPrompt()})
	}
	newMsgs = append(newMsgs, model.Message{Role: "user", Content: "## Conversation Summary\n" + summary})
	newMsgs = append(newMsgs, kept...)
	s.messages = newMsgs
	sessionID := s.sessionID
	s.mu.Unlock()

	if s.store != nil && sessionID != "" {
		if _, err := s.store.Compact(ctx, sessionID, summary, keep); err != nil {
			return err
		}
	}
	return nil
}

func (s *Session) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.messages) > 0 && s.messages[0].Role == "system" {
		s.messages = s.messages[:1]
		return
	}
	s.messages = nil
}

func (s *Session) Messages() []model.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]model.Message, len(s.messages))
	copy(result, s.messages)
	return result
}

// Title returns a short title guess for a new session.
func (s *Session) Title() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.messages {
		if m.Role == "user" && strings.TrimSpace(m.Content) != "" {
			t := strings.Join(strings.Fields(m.Content), " ")
			if len([]rune(t)) > 40 {
				t = string([]rune(t)[:40]) + "…"
			}
			return t
		}
	}
	return ""
}
