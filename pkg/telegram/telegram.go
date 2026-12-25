package telegram

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mymmrac/telego"
	tu "github.com/mymmrac/telego/telegoutil"

	"github.com/nene-agent/nene/pkg/bus"
	"github.com/nene-agent/nene/pkg/netbridge"
)

type TelegramConfig struct {
	Token        string                       `json:"token"`
	AllowFrom    []string                     `json:"allow_from"`
	StreamMode   bool                         `json:"stream_mode"`
	ManualStream bool                         `json:"-"` // the OS kernel forwards stream events itself
	HTTPClient   *http.Client                 `json:"-"`
	ReadFile     func(string) (string, error) `json:"-"` // VFS reader for attachments
	WriteFile    func(string, []byte) error   `json:"-"` // VFS writer for incoming media
}

type StreamState struct {
	messageID       int
	chatID          int64
	mu              sync.RWMutex
	parts           map[string]*Part
	toolCalls       map[string]*Part
	toolCallList    []string
	currentText     *Part
	iteration       int
	isStreaming     bool
	lastUpdate      time.Time
	lastMessageSent time.Time
}

type Part struct {
	ID         string
	Type       string
	Text       string
	ToolName   string
	ToolCallID string
	State      map[string]interface{}
}

func NewStreamState() *StreamState {
	return &StreamState{
		parts:           make(map[string]*Part),
		toolCalls:       make(map[string]*Part),
		toolCallList:    make([]string, 0),
		lastUpdate:      time.Now(),
		lastMessageSent: time.Time{},
	}
}

func (s *StreamState) SetMessageID(id int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messageID = id
}

func (s *StreamState) SetLastMessageSent(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastMessageSent = t
}

func (s *StreamState) GetMessageID() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.messageID
}

func (s *StreamState) SetChatID(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.chatID = id
}

func (s *StreamState) GetChatID() int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.chatID
}

func (s *StreamState) AddPart(part *Part) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.parts[part.ID] = part
}

func (s *StreamState) GetPart(id string) *Part {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.parts[id]
}

func (s *StreamState) SetCurrentText(part *Part) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.currentText = part
}

func (s *StreamState) UpdatePartDelta(partID string, delta string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if part, ok := s.parts[partID]; ok {
		part.Text += delta
		s.lastUpdate = time.Now()
	}
}

func (s *StreamState) AddToolCall(id string, part *Part) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.toolCalls[id] = part
	s.toolCallList = append(s.toolCallList, id)
}

func (s *StreamState) GetToolCall(id string) *Part {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.toolCalls[id]
}

func (s *StreamState) ShouldUpdate(interval time.Duration) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastMessageSent.IsZero() || time.Since(s.lastMessageSent) > interval
}

func (s *StreamState) Touch() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastMessageSent = time.Now()
}

func (s *StreamState) SetToolResult(id, output string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if part, ok := s.toolCalls[id]; ok {
		if part.State == nil {
			part.State = make(map[string]interface{})
		}
		part.State["status"] = "completed"
		part.State["output"] = output
	}
}

func (s *StreamState) SetToolError(id, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if part, ok := s.toolCalls[id]; ok {
		if part.State == nil {
			part.State = make(map[string]interface{})
		}
		part.State["status"] = "error"
		part.State["error"] = errMsg
	}
}

func (s *StreamState) HasToolCalls() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.toolCalls) > 0
}

// ToolDetails returns the recorded tool calls in stream order.
func (s *StreamState) ToolDetails() []ToolDetailItem {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items := make([]ToolDetailItem, 0, len(s.toolCalls))
	seen := make(map[string]bool, len(s.toolCalls))
	add := func(id string, part *Part) {
		if part == nil || seen[id] {
			return
		}
		seen[id] = true
		item := ToolDetailItem{
			ToolName: part.ToolName,
			ToolID:   id,
		}
		if input, ok := part.State["input"].(map[string]interface{}); ok {
			item.Input = input
		}
		if output, ok := part.State["output"].(string); ok {
			item.Output = output
		}
		if errMsg, ok := part.State["error"].(string); ok {
			item.Error = errMsg
		}
		items = append(items, item)
	}
	for _, id := range s.toolCallList {
		add(id, s.toolCalls[id])
	}
	for id, part := range s.toolCalls {
		add(id, part)
	}
	return items
}

func (s *StreamState) GetFinalText() string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.currentText != nil && s.currentText.Text != "" {
		return s.currentText.Text
	}

	var finalText string
	for _, part := range s.parts {
		if part.Type == "text" && len(part.Text) > len(finalText) {
			finalText = part.Text
		}
	}
	return finalText
}

func (s *StreamState) GetDisplayContent() string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var parts []string

	if s.iteration > 0 {
		parts = append(parts, fmt.Sprintf("Step %d", s.iteration))
	}

	if len(s.toolCalls) > 0 {
		var toolIDsToShow []string
		if len(s.toolCallList) <= 3 {
			toolIDsToShow = s.toolCallList
		} else {
			toolIDsToShow = s.toolCallList[len(s.toolCallList)-3:]
		}

		for _, toolID := range toolIDsToShow {
			tool := s.toolCalls[toolID]
			if tool == nil || tool.ToolName == "" {
				continue
			}

			var toolBlock strings.Builder
			toolHeader := fmt.Sprintf("%s", tool.ToolName)
			if status, ok := tool.State["status"].(string); ok {
				switch status {
				case "pending":
					toolHeader += " ⏳"
				case "running":
					toolHeader += " [running]"
				case "completed":
					toolHeader += " [done]"
				case "error":
					toolHeader += " [error]"
				}
			}
			toolBlock.WriteString(toolHeader)
			toolBlock.WriteString("\n")

			if input, ok := tool.State["input"].(map[string]interface{}); ok && len(input) > 0 {
				argsJSON, _ := json.MarshalIndent(input, "", "  ")
				argsStr := string(argsJSON)
				maxInputLen := 200
				if len(argsStr) > maxInputLen {
					argsStr = argsStr[:maxInputLen] + "..."
				}
				toolBlock.WriteString("```\nInput:\n")
				toolBlock.WriteString(argsStr)
				toolBlock.WriteString("\n```")
			}

			if output, ok := tool.State["output"].(string); ok && output != "" {
				maxOutputLen := 150
				displayOutput := output
				if len(output) > maxOutputLen {
					displayOutput = output[:maxOutputLen] + "..."
				}
				toolBlock.WriteString("```\nOutput:\n")
				toolBlock.WriteString(displayOutput)
				toolBlock.WriteString("\n```")
			}

			parts = append(parts, toolBlock.String())
		}

		if len(s.toolCallList) > 3 {
			parts = append(parts, fmt.Sprintf("... and %d more", len(s.toolCallList)-3))
		}
	}

	finalText := ""
	if s.currentText != nil && s.currentText.Text != "" {
		finalText = s.currentText.Text
	} else {
		for _, part := range s.parts {
			if part.Type == "text" && len(part.Text) > len(finalText) {
				finalText = part.Text
			}
		}
	}

	if finalText != "" {
		if len(parts) > 0 {
			parts = append(parts, "")
		}
		parts = append(parts, finalText)
	}

	return strings.Join(parts, "\n")
}

type TelegramChannel struct {
	*BaseChannel
	bot          *telego.Bot
	config       TelegramConfig
	streamStates sync.Map
	toolDetails  sync.Map
}

type ToolDetails struct {
	OriginalContent string
	Tools           []ToolDetailItem
}

type ToolDetailItem struct {
	ToolName string
	ToolID   string
	Input    map[string]interface{}
	Output   string
	Error    string
}

func NewTelegramChannel(cfg TelegramConfig, messageBus *bus.MessageBus) (*TelegramChannel, error) {
	client := cfg.HTTPClient
	if client == nil {
		client = netbridge.NewClient(0)
	}
	opts := []telego.BotOption{telego.WithHTTPClient(client)}

	bot, err := telego.NewBot(cfg.Token, opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create telegram bot: %w", err)
	}

	base := NewBaseChannel("telegram", messageBus, cfg.AllowFrom)

	return &TelegramChannel{
		BaseChannel: base,
		bot:         bot,
		config:      cfg,
	}, nil
}

func (c *TelegramChannel) Start(ctx context.Context) error {
	// Do not perform any network call synchronously here: in the WebAssembly
	// runtime this function can be called from a JS callback (for example
	// while saving settings), and blocking the JS event loop would deadlock
	// the Go runtime. Long polling and identity lookups run in goroutines.
	updates, err := c.bot.UpdatesViaLongPolling(ctx, &telego.GetUpdatesParams{
		Timeout: 30,
	})
	if err != nil {
		return fmt.Errorf("failed to start long polling: %w", err)
	}

	c.setRunning(true)
	slog.Info("telegram long polling started")
	go c.registerBotCommands(ctx)

	if !c.config.ManualStream {
		go c.handleStreamMessages(ctx)
	}

	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case update, ok := <-updates:
				if !ok {
					slog.Info("telegram updates channel closed")
					c.setRunning(false)
					return
				}
				if update.Message != nil {
					c.handleMessage(ctx, update)
				} else if update.CallbackQuery != nil {
					c.handleCallbackQuery(ctx, update)
				}
			}
		}
	}()

	return nil
}

var botCommands = []telego.BotCommand{
	{Command: "new", Description: "Start a new conversation"},
	{Command: "reset", Description: "Reset conversation context"},
	{Command: "help", Description: "Show available commands"},
	{Command: "sessions", Description: "List recent conversations"},
	{Command: "resume", Description: "Resume a conversation: /resume <n|id>"},
	{Command: "rename", Description: "Rename this conversation"},
	{Command: "model", Description: "Show or switch the model"},
	{Command: "compact", Description: "Summarize and compact context"},
	{Command: "handoff", Description: "Replace context with handoff text"},
	{Command: "export", Description: "Export this conversation"},
	{Command: "memory", Description: "Manage memory"},
	{Command: "status", Description: "Show session status"},
	{Command: "skills", Description: "List available skills"},
	{Command: "templates", Description: "List prompt templates"},
}

func (c *TelegramChannel) registerBotCommands(ctx context.Context) {
	if err := c.bot.SetMyCommands(ctx, &telego.SetMyCommandsParams{Commands: botCommands}); err != nil {
		slog.Warn("telegram setMyCommands failed", "err", err)
	}
}

// ResetContext clears in-memory streaming state so the next Telegram message
// starts with a fresh conversation after a context reset.
func (c *TelegramChannel) ResetContext() {
	c.streamStates.Range(func(key, _ any) bool {
		c.streamStates.Delete(key)
		return true
	})
	c.toolDetails.Range(func(key, _ any) bool {
		c.toolDetails.Delete(key)
		return true
	})
}

func (c *TelegramChannel) Stop(ctx context.Context) error {
	slog.Info("stopping telegram bot")
	c.setRunning(false)
	return nil
}

func (c *TelegramChannel) handleStreamMessages(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
			msg, ok := c.bus.SubscribeStream(ctx)
			if !ok {
				continue
			}

			if msg.Channel != "telegram" {
				continue
			}

			c.handleStreamEvent(ctx, msg)
		}
	}
}

// HandleStreamMessage lets the OS kernel forward stream events when
// ManualStream is enabled.
func (c *TelegramChannel) HandleStreamMessage(ctx context.Context, msg bus.StreamMessage) {
	if msg.Channel != "telegram" {
		return
	}
	c.handleStreamEvent(ctx, msg)
}

func (c *TelegramChannel) handleStreamEvent(ctx context.Context, msg bus.StreamMessage) {
	chatID, err := parseChatID(msg.ChatID)
	if err != nil {
		return
	}

	stateInterface, _ := c.streamStates.LoadOrStore(msg.ChatID, NewStreamState())
	state := stateInterface.(*StreamState)

	switch msg.Type {
	case bus.StreamEventTextStart:
		part := &Part{
			ID:   msg.Delta,
			Type: "text",
			Text: "",
		}
		state.AddPart(part)
		state.SetCurrentText(part)

	case bus.StreamEventTextDelta:
		if part := state.GetPart(msg.Delta); part != nil {
			state.UpdatePartDelta(msg.Delta, msg.Content)
		} else {
			state.UpdatePartDelta("main", msg.Content)
		}
		if state.ShouldUpdate(500 * time.Millisecond) {
			c.updateStreamMessage(ctx, chatID, state)
			state.Touch()
		}

	case bus.StreamEventTextEnd:
		c.updateStreamMessage(ctx, chatID, state)

	case bus.StreamEventToolCall:
		part := &Part{
			ID:         msg.ToolCallID,
			Type:       "tool",
			ToolName:   msg.ToolName,
			ToolCallID: msg.ToolCallID,
			State: map[string]interface{}{
				"status": "running",
				"input":  msg.ToolArgs,
			},
		}
		state.AddPart(part)
		state.AddToolCall(msg.ToolCallID, part)
		c.updateStreamMessage(ctx, chatID, state)
		state.Touch()

	case bus.StreamEventToolResult:
		state.SetToolResult(msg.ToolCallID, msg.ToolResult)
		c.updateStreamMessage(ctx, chatID, state)
		state.Touch()

	case bus.StreamEventToolError:
		state.SetToolError(msg.ToolCallID, msg.Error)
		c.updateStreamMessage(ctx, chatID, state)
		state.Touch()

	case bus.StreamEventFinish:
		c.finalizeStreamMessage(ctx, chatID, state)
		c.streamStates.Delete(msg.ChatID)

	case bus.StreamEventError:
		c.sendErrorMessage(ctx, chatID, msg.Content)
		c.streamStates.Delete(msg.ChatID)
	}
}

func (c *TelegramChannel) updateStreamMessage(ctx context.Context, chatID int64, state *StreamState) {
	content := state.GetDisplayContent()
	if content == "" {
		return
	}
	parsed := parseTelegramContent(content, c.config.ReadFile)
	if strings.TrimSpace(parsed.Text) == "" {
		return
	}

	htmlContent := markdownToTelegramHTML(parsed.Text)

	const maxLength = 4000
	if len(htmlContent) > maxLength {
		htmlContent = htmlContent[:maxLength] + "\n\n<i>[Message truncated]</i>"
	}

	messageID := state.GetMessageID()
	if messageID != 0 {
		editMsg := tu.EditMessageText(tu.ID(chatID), messageID, htmlContent)
		editMsg.ParseMode = telego.ModeHTML
		if _, err := c.bot.EditMessageText(ctx, editMsg); err != nil {
			c.sendNewStreamMessage(ctx, chatID, state, htmlContent)
		}
	} else {
		c.sendNewStreamMessage(ctx, chatID, state, htmlContent)
	}
}

func (c *TelegramChannel) sendNewStreamMessage(ctx context.Context, chatID int64, state *StreamState, htmlContent string) {
	msg := tu.Message(tu.ID(chatID), htmlContent)
	msg.ParseMode = telego.ModeHTML

	if oldMsgID := state.GetMessageID(); oldMsgID != 0 {
		c.bot.DeleteMessage(ctx, &telego.DeleteMessageParams{
			ChatID:    telego.ChatID{ID: chatID},
			MessageID: oldMsgID,
		})
	}

	sentMsg, err := c.bot.SendMessage(ctx, msg)
	if err != nil {
		msg.ParseMode = ""
		sentMsg, err = c.bot.SendMessage(ctx, msg)
		if err != nil {
			return
		}
	}

	state.SetMessageID(sentMsg.MessageID)
	state.SetChatID(chatID)
	state.SetLastMessageSent(time.Now())
}

func (c *TelegramChannel) finalizeStreamMessage(ctx context.Context, chatID int64, state *StreamState) {
	messageID := state.GetMessageID()
	finalContent := state.GetFinalText()
	parsed := parseTelegramContent(finalContent, c.config.ReadFile)
	finalHTML := markdownToTelegramHTML(parsed.Text)

	if messageID != 0 {
		const maxLength = 4000
		if len(finalHTML) > maxLength {
			finalHTML = finalHTML[:maxLength] + "\n\n<i>[Message truncated]</i>"
		}
		if finalHTML == "" {
			if len(parsed.Tables) > 0 || len(parsed.Photos) > 0 || len(parsed.Documents) > 0 {
				c.bot.DeleteMessage(ctx, &telego.DeleteMessageParams{
					ChatID:    telego.ChatID{ID: chatID},
					MessageID: messageID,
				})
			} else {
				finalHTML = "Completed"
			}
		}
		if finalHTML != "" {
			editMsg := tu.EditMessageText(tu.ID(chatID), messageID, finalHTML)
			editMsg.ParseMode = telego.ModeHTML

			hasTools := state.HasToolCalls()
			if hasTools {
				editMsg.ReplyMarkup = tu.InlineKeyboard(
					tu.InlineKeyboardRow(
						tu.InlineKeyboardButton("View Details").WithCallbackData("view_details:0"),
					),
				)
			}

			if _, err := c.bot.EditMessageText(ctx, editMsg); err == nil && hasTools {
				c.toolDetails.Store(fmt.Sprintf("%d", messageID), &ToolDetails{
					OriginalContent: finalHTML,
					Tools:           state.ToolDetails(),
				})
			}
		}
	} else if finalHTML != "" {
		c.sendNewStreamMessage(ctx, chatID, state, finalHTML)
	}
	c.sendParsedMedia(ctx, chatID, parsed)
}

func (c *TelegramChannel) sendParsedMedia(ctx context.Context, chatID int64, parsed parsedTelegramContent) {
	for _, table := range parsed.Tables {
		png, err := renderTablePNG(table)
		if err != nil {
			// Fallback: deliver the table as a preformatted block.
			msg := tu.Message(tu.ID(chatID), "<pre>"+escapeHTML(table)+"</pre>")
			msg.ParseMode = telego.ModeHTML
			if _, err := c.bot.SendMessage(ctx, msg); err != nil {
				msg.ParseMode = ""
				msg.Text = table
				c.bot.SendMessage(ctx, msg)
			}
			continue
		}
		_ = c.sendPhoto(ctx, chatID, telegramPhoto{Data: png, Name: "table.png"})
	}
	for _, photo := range parsed.Photos {
		if err := c.sendPhoto(ctx, chatID, photo); err != nil && len(photo.Data) > 0 {
			_ = c.sendDocument(ctx, chatID, telegramDocument{Data: photo.Data, Name: photo.Name, Caption: photo.Caption})
		}
	}
	for _, doc := range parsed.Documents {
		_ = c.sendDocument(ctx, chatID, doc)
	}
}

func (c *TelegramChannel) sendPhoto(ctx context.Context, chatID int64, photo telegramPhoto) error {
	if len(photo.Data) == 0 && photo.URL == "" {
		return nil
	}
	var input telego.InputFile
	if len(photo.Data) > 0 {
		name := photo.Name
		if name == "" {
			name = "image.png"
		}
		input = tu.FileFromBytes(photo.Data, name)
	} else {
		input = tu.FileFromURL(photo.URL)
	}
	params := tu.Photo(tu.ID(chatID), input)
	if photo.Caption != "" {
		params.Caption = photo.Caption
	}
	_, err := c.bot.SendPhoto(ctx, params)
	return err
}

func (c *TelegramChannel) sendDocument(ctx context.Context, chatID int64, doc telegramDocument) error {
	if len(doc.Data) == 0 && doc.URL == "" {
		return nil
	}
	var input telego.InputFile
	if len(doc.Data) > 0 {
		name := doc.Name
		if name == "" {
			name = "file.bin"
		}
		input = tu.FileFromBytes(doc.Data, name)
	} else {
		input = tu.FileFromURL(doc.URL)
	}
	params := tu.Document(tu.ID(chatID), input)
	if doc.Caption != "" {
		params.Caption = doc.Caption
	}
	_, err := c.bot.SendDocument(ctx, params)
	return err
}

func (c *TelegramChannel) Send(ctx context.Context, msg bus.OutboundMessage) error {
	if !c.IsRunning() {
		return fmt.Errorf("telegram bot not running")
	}

	chatID, err := parseChatID(msg.ChatID)
	if err != nil {
		return fmt.Errorf("invalid chat ID: %w", err)
	}

	if msg.Content == "" {
		return nil
	}

	parsed := parseTelegramContent(msg.Content, c.config.ReadFile)
	if strings.TrimSpace(parsed.Text) != "" {
		for _, chunk := range splitMessage(parsed.Text, 3000) {
			finalContent := markdownToTelegramHTML(chunk)
			const maxLength = 4000
			if len(finalContent) > maxLength {
				finalContent = finalContent[:maxLength] + "\n\n<i>[Message truncated]</i>"
			}

			tgMsg := tu.Message(tu.ID(chatID), finalContent)
			tgMsg.ParseMode = telego.ModeHTML

			if _, err := c.bot.SendMessage(ctx, tgMsg); err != nil {
				tgMsg.ParseMode = ""
				tgMsg.Text = chunk
				if _, err := c.bot.SendMessage(ctx, tgMsg); err != nil {
					return err
				}
			}
		}
	}
	c.sendParsedMedia(ctx, chatID, parsed)

	return nil
}

// splitMessage splits long text into chunks at line boundaries (or rune
// boundaries for very long lines) so Telegram's 4096 character limit is not
// hit, e.g. when /export sends a whole conversation.
func splitMessage(text string, maxLen int) []string {
	if maxLen <= 0 || len([]rune(text)) <= maxLen {
		return []string{text}
	}
	runes := []rune(text)
	var chunks []string
	for len(runes) > 0 {
		if len(runes) <= maxLen {
			chunks = append(chunks, string(runes))
			break
		}
		cut := -1
		for i := maxLen; i > maxLen/2; i-- {
			if runes[i] == '\n' {
				cut = i + 1
				break
			}
		}
		if cut < 0 {
			cut = maxLen
		}
		chunks = append(chunks, string(runes[:cut]))
		runes = runes[cut:]
	}
	return chunks
}

func (c *TelegramChannel) handleMessage(ctx context.Context, update telego.Update) {
	message := update.Message
	if message == nil {
		return
	}

	user := message.From
	if user == nil {
		return
	}

	userID := fmt.Sprintf("%d", user.ID)
	senderID := userID
	if user.Username != "" {
		senderID = fmt.Sprintf("%s|%s", userID, user.Username)
	}

	if !c.IsAllowed(userID) && !c.IsAllowed(senderID) {
		return
	}

	chatID := message.Chat.ID
	content := ""
	if message.Text != "" {
		content = message.Text
	}
	if message.Caption != "" {
		if content != "" {
			content += "\n"
		}
		content += message.Caption
	}

	media := c.collectIncomingMedia(ctx, message)

	if content == "" && len(media) == 0 {
		return
	}

	c.bot.SendChatAction(ctx, tu.ChatAction(tu.ID(chatID), telego.ChatActionTyping))

	stateInterface, _ := c.streamStates.LoadOrStore(fmt.Sprintf("%d", chatID), NewStreamState())
	state := stateInterface.(*StreamState)
	state.SetChatID(chatID)

	metadata := map[string]string{
		"message_id": fmt.Sprintf("%d", message.MessageID),
		"user_id":    fmt.Sprintf("%d", user.ID),
		"username":   user.Username,
		"first_name": user.FirstName,
	}

	c.HandleMessage(senderID, fmt.Sprintf("%d", chatID), content, media, metadata, c.config.StreamMode)
}

func (c *TelegramChannel) collectIncomingMedia(ctx context.Context, message *telego.Message) []string {
	type mediaRef struct {
		fileID   string
		fileName string
		index    int
	}
	var refs []mediaRef
	if message.Photo != nil && len(message.Photo) > 0 {
		best := message.Photo[len(message.Photo)-1]
		for _, p := range message.Photo {
			if p.Width*p.Height > best.Width*best.Height {
				best = p
			}
		}
		if best.FileID != "" {
			refs = append(refs, mediaRef{fileID: best.FileID, index: 0})
		}
	}
	if doc := message.Document; doc != nil && strings.HasPrefix(strings.ToLower(doc.MimeType), "image/") && doc.MimeType != "image/svg+xml" {
		refs = append(refs, mediaRef{fileID: doc.FileID, fileName: doc.FileName, index: len(refs)})
	}
	if len(refs) == 0 {
		return nil
	}
	client := c.config.HTTPClient
	if client == nil {
		client = netbridge.NewClient(60 * time.Second)
	}
	var out []string
	for _, ref := range refs {
		file, err := c.bot.GetFile(ctx, &telego.GetFileParams{FileID: ref.fileID})
		if err != nil || file == nil || file.FilePath == "" {
			slog.Warn("telegram getFile failed", "err", err)
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.bot.FileDownloadURL(file.FilePath), nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err != nil {
			slog.Warn("telegram download image failed", "err", err)
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
		resp.Body.Close()
		if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 || len(data) == 0 {
			slog.Warn("telegram image read failed", "status", resp.StatusCode, "err", readErr)
			continue
		}
		ext := imageExt(file.FilePath, ref.fileName, data)
		name := fmt.Sprintf("telegram-%d-%d-%d.%s", message.Chat.ID, message.MessageID, ref.index, ext)
		path := "/workspace/uploads/" + name
		if c.config.WriteFile != nil {
			if err := c.config.WriteFile(path, data); err != nil {
				slog.Warn("telegram save image failed", "err", err)
				continue
			}
			out = append(out, path)
		} else {
			out = append(out, "data:"+imageMime(ext)+";base64,"+base64.StdEncoding.EncodeToString(data))
		}
	}
	return out
}

func imageExt(filePath, fileName string, data []byte) string {
	if len(data) > 0 {
		switch http.DetectContentType(data) {
		case "image/png":
			return "png"
		case "image/webp":
			return "webp"
		case "image/gif":
			return "gif"
		case "image/jpeg":
			return "jpg"
		}
	}
	for _, name := range []string{fileName, filePath} {
		switch strings.ToLower(path.Ext(name)) {
		case ".jpg", ".jpeg":
			return "jpg"
		case ".png":
			return "png"
		case ".webp":
			return "webp"
		case ".gif":
			return "gif"
		}
	}
	return "jpg"
}

func imageMime(ext string) string {
	switch ext {
	case "png":
		return "image/png"
	case "webp":
		return "image/webp"
	case "gif":
		return "image/gif"
	default:
		return "image/jpeg"
	}
}

func (c *TelegramChannel) handleCallbackQuery(ctx context.Context, update telego.Update) {
	if update.CallbackQuery == nil {
		return
	}

	callback := update.CallbackQuery
	data := callback.Data

	if strings.HasPrefix(data, "view_details:") {
		msg := callback.Message
		if msg == nil {
			c.bot.AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
				CallbackQueryID: callback.ID,
				Text:            "Message not found",
				ShowAlert:       true,
			})
			return
		}

		chatID, messageID, ok := extractChatAndMessageID(msg)
		if !ok {
			c.bot.AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
				CallbackQueryID: callback.ID,
				Text:            "Cannot access message",
				ShowAlert:       true,
			})
			return
		}

		detailsInterface, ok := c.toolDetails.Load(fmt.Sprintf("%d", messageID))
		if !ok {
			c.bot.AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
				CallbackQueryID: callback.ID,
				Text:            "Details not found",
				ShowAlert:       true,
			})
			return
		}
		details := detailsInterface.(*ToolDetails)

		pageStr := strings.TrimPrefix(data, "view_details:")
		page := 0
		fmt.Sscanf(pageStr, "%d", &page)

		c.showToolDetailPage(ctx, chatID, int64(messageID), details, page, callback.ID)
	}
}

func (c *TelegramChannel) showToolDetailPage(ctx context.Context, chatID, messageID int64, details *ToolDetails, page int, callbackID string) {
	if page < 0 {
		page = 0
	}
	if page > len(details.Tools) {
		page = len(details.Tools)
	}

	var content string
	var keyboard *telego.InlineKeyboardMarkup

	if page == 0 {
		content = details.OriginalContent
		if len(details.Tools) > 0 {
			keyboard = tu.InlineKeyboard(
				tu.InlineKeyboardRow(
					tu.InlineKeyboardButton("View Details").WithCallbackData("view_details:1"),
				),
			)
		}
	} else {
		toolIdx := page - 1
		if toolIdx >= len(details.Tools) {
			toolIdx = len(details.Tools) - 1
		}
		tool := details.Tools[toolIdx]

		var sb strings.Builder
		sb.WriteString(fmt.Sprintf("<b>Tool %d/%d: %s</b>\n", page, len(details.Tools), tool.ToolName))
		sb.WriteString(fmt.Sprintf("ID: <code>%s</code>\n", tool.ToolID))

		if tool.Input != nil && len(tool.Input) > 0 {
			argsJSON, _ := json.MarshalIndent(tool.Input, "", "  ")
			argsStr := string(argsJSON)
			if len(argsStr) > 1500 {
				argsStr = argsStr[:1500] + "\n...[truncated]"
			}
			sb.WriteString(fmt.Sprintf("\n<b>Input:</b>\n<pre>%s</pre>\n", escapeHTML(argsStr)))
		}

		if tool.Output != "" {
			output := tool.Output
			if len(output) > 1500 {
				output = output[:1500] + "\n...[truncated]"
			}
			sb.WriteString(fmt.Sprintf("\n<b>Output:</b>\n<pre>%s</pre>\n", escapeHTML(output)))
		}

		if tool.Error != "" {
			errMsg := tool.Error
			if len(errMsg) > 1000 {
				errMsg = errMsg[:1000] + "\n...[truncated]"
			}
			sb.WriteString(fmt.Sprintf("\n<b>Error:</b>\n<pre>%s</pre>\n", escapeHTML(errMsg)))
		}

		content = sb.String()

		var buttons []telego.InlineKeyboardButton
		if page > 1 {
			buttons = append(buttons, tu.InlineKeyboardButton("◀ Prev").WithCallbackData(fmt.Sprintf("view_details:%d", page-1)))
		}
		buttons = append(buttons, tu.InlineKeyboardButton("Back").WithCallbackData("view_details:0"))
		if page < len(details.Tools) {
			buttons = append(buttons, tu.InlineKeyboardButton("Next ▶").WithCallbackData(fmt.Sprintf("view_details:%d", page+1)))
		}
		keyboard = tu.InlineKeyboard(tu.InlineKeyboardRow(buttons...))
	}

	editMsg := tu.EditMessageText(tu.ID(chatID), int(messageID), content)
	editMsg.ParseMode = telego.ModeHTML
	if keyboard != nil {
		editMsg.ReplyMarkup = keyboard
	}

	c.bot.EditMessageText(ctx, editMsg)

	c.bot.AnswerCallbackQuery(ctx, &telego.AnswerCallbackQueryParams{
		CallbackQueryID: callbackID,
	})
}

func extractChatAndMessageID(msg telego.MaybeInaccessibleMessage) (int64, int, bool) {
	switch m := msg.(type) {
	case *telego.Message:
		return m.Chat.ID, m.MessageID, true
	default:
		return 0, 0, false
	}
}

func (c *TelegramChannel) sendErrorMessage(ctx context.Context, chatID int64, errorMsg string) {
	htmlContent := markdownToTelegramHTML(fmt.Sprintf("Error: %s", errorMsg))
	msg := tu.Message(tu.ID(chatID), htmlContent)
	msg.ParseMode = telego.ModeHTML
	c.bot.SendMessage(ctx, msg)
}

func parseChatID(chatIDStr string) (int64, error) {
	return strconv.ParseInt(strings.TrimSpace(chatIDStr), 10, 64)
}

func markdownToTelegramHTML(text string) string {
	if text == "" {
		return ""
	}

	codeBlocks := extractCodeBlocks(text)
	text = codeBlocks.text

	inlineCodes := extractInlineCodes(text)
	text = inlineCodes.text

	// Escape raw HTML first, then apply Markdown formatting so generated
	// Telegram HTML tags are not escaped themselves.
	text = escapeHTML(text)

	text = regexp.MustCompile(`(?m)^#{1,6}\s+(.+)$`).ReplaceAllString(text, "<b>$1</b>")
	text = regexp.MustCompile(`(?m)^>\s*(.*)$`).ReplaceAllString(text, "<blockquote>$1</blockquote>")
	text = regexp.MustCompile(`(?m)^---+\s*$`).ReplaceAllString(text, "──────────────")

	text = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`).ReplaceAllString(text, `<a href="$2">$1</a>`)
	text = regexp.MustCompile(`\*\*(.+?)\*\*`).ReplaceAllString(text, "<b>$1</b>")
	text = regexp.MustCompile(`__(.+?)__`).ReplaceAllString(text, "<b>$1</b>")
	text = regexp.MustCompile(`(^|[^\*])\*([^\*]+?)\*([^\*]|$)`).ReplaceAllString(text, "$1<i>$2</i>$3")
	text = regexp.MustCompile(`(^|[^_])_([^_]+?)_([^_]|$)`).ReplaceAllString(text, "$1<i>$2</i>$3")
	text = regexp.MustCompile(`~~(.+?)~~`).ReplaceAllString(text, "<s>$1</s>")
	text = regexp.MustCompile(`(?m)^[-*]\s+(.+)$`).ReplaceAllString(text, "• $1")
	text = regexp.MustCompile(`(?m)^(\d+)\.\s+(.+)$`).ReplaceAllString(text, "$1. $2")

	for i, code := range inlineCodes.codes {
		escaped := escapeHTML(code)
		text = strings.ReplaceAll(text, fmt.Sprintf("\x00IC%d\x00", i), fmt.Sprintf("<code>%s</code>", escaped))
	}

	for i, code := range codeBlocks.codes {
		escaped := escapeHTML(code)
		text = strings.ReplaceAll(text, fmt.Sprintf("\x00CB%d\x00", i), fmt.Sprintf("<pre><code>%s</code></pre>", escaped))
	}

	text = strings.ReplaceAll(text, "\n\n", "\n")

	return text
}

type codeBlockMatch struct {
	text  string
	codes []string
}

func extractCodeBlocks(text string) codeBlockMatch {
	re := regexp.MustCompile("```[\\w]*\\n?([\\s\\S]*?)```")
	matches := re.FindAllStringSubmatch(text, -1)

	codes := make([]string, 0, len(matches))
	for _, match := range matches {
		codes = append(codes, match[1])
	}

	i := 0
	text = re.ReplaceAllStringFunc(text, func(m string) string {
		placeholder := fmt.Sprintf("\x00CB%d\x00", i)
		i++
		return placeholder
	})

	return codeBlockMatch{text: text, codes: codes}
}

type inlineCodeMatch struct {
	text  string
	codes []string
}

func extractInlineCodes(text string) inlineCodeMatch {
	re := regexp.MustCompile("`([^`]+)`")
	matches := re.FindAllStringSubmatch(text, -1)

	codes := make([]string, 0, len(matches))
	for _, match := range matches {
		codes = append(codes, match[1])
	}

	i := 0
	text = re.ReplaceAllStringFunc(text, func(m string) string {
		placeholder := fmt.Sprintf("\x00IC%d\x00", i)
		i++
		return placeholder
	})

	return inlineCodeMatch{text: text, codes: codes}
}

func escapeHTML(text string) string {
	text = strings.ReplaceAll(text, "&", "&amp;")
	text = strings.ReplaceAll(text, "<", "&lt;")
	text = strings.ReplaceAll(text, ">", "&gt;")
	return text
}
