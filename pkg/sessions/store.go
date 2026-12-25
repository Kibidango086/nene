// Package sessions is the conversation store of Nene. Sessions and their
// messages are persisted as JSON in the virtual filesystem at
// /var/sessions/state.json.
package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/nene-agent/nene/pkg/memory"
	"github.com/nene-agent/nene/pkg/model"
	"github.com/nene-agent/nene/pkg/vfs"
)

const statePath = "/var/sessions/state.json"

type Session struct {
	ID          string    `json:"id"`
	Key         string    `json:"key"`
	Channel     string    `json:"channel"`
	ChatID      string    `json:"chat_id"`
	UserID      string    `json:"user_id,omitempty"`
	Username    string    `json:"username,omitempty"`
	Title       string    `json:"title"`
	Provider    string    `json:"provider,omitempty"`
	Model       string    `json:"model,omitempty"`
	ModelLocked bool      `json:"model_locked,omitempty"`
	Archived    bool      `json:"archived"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Message struct {
	ID         string           `json:"id"`
	SessionID  string           `json:"session_id"`
	Seq        int              `json:"seq"`
	Role       string           `json:"role"`
	Content    string           `json:"content"`
	Images     []string         `json:"images,omitempty"`
	ToolCalls  []model.ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolName   string           `json:"tool_name,omitempty"`
	InContext  bool             `json:"in_context"`
	CreatedAt  time.Time        `json:"created_at"`
}

type stateData struct {
	Sessions []*Session `json:"sessions"`
	Messages []*Message `json:"messages"`
}

type Store struct {
	fs    *vfs.FS
	mu    sync.Mutex
	state stateData
}

func NewStore(fs *vfs.FS) (*Store, error) {
	s := &Store{fs: fs}
	if raw, err := fs.ReadFile(statePath); err == nil {
		if err := json.Unmarshal(raw, &s.state); err != nil {
			return nil, fmt.Errorf("parse sessions state: %w", err)
		}
	} else if !errors.Is(err, vfs.ErrNotExist) {
		return nil, err
	}
	return s, nil
}

func (s *Store) persistLocked() error {
	data, err := json.Marshal(&s.state)
	if err != nil {
		return err
	}
	return s.fs.WriteFile(statePath, data)
}

func (s *Store) Close() error { return nil }

func (s *Store) findSessionLocked(id string) *Session {
	for _, sess := range s.state.Sessions {
		if sess.ID == id {
			return sess
		}
	}
	return nil
}

func (s *Store) CreateSession(ctx context.Context, key, channel, chatID, userID, username, provider, modelName string) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	sess := &Session{
		ID:        uuid.NewString(),
		Key:       key,
		Channel:   channel,
		ChatID:    chatID,
		UserID:    userID,
		Username:  username,
		Provider:  provider,
		Model:     modelName,
		CreatedAt: now,
		UpdatedAt: now,
	}
	s.state.Sessions = append(s.state.Sessions, sess)
	if err := s.persistLocked(); err != nil {
		return nil, err
	}
	cp := *sess
	return &cp, nil
}

func (s *Store) GetSession(ctx context.Context, id string) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.findSessionLocked(id)
	if sess == nil {
		return nil, nil
	}
	cp := *sess
	return &cp, nil
}

func (s *Store) LatestSession(ctx context.Context, key string) (*Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var latest *Session
	for _, sess := range s.state.Sessions {
		if sess.Key != key || sess.Archived {
			continue
		}
		if latest == nil || sess.UpdatedAt.After(latest.UpdatedAt) {
			latest = sess
		}
	}
	if latest == nil {
		return nil, nil
	}
	cp := *latest
	return &cp, nil
}

func (s *Store) ListSessions(ctx context.Context, key string, limit int) ([]*Session, error) {
	if limit <= 0 {
		limit = 20
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Session
	for _, sess := range s.state.Sessions {
		if sess.Key != key {
			continue
		}
		cp := *sess
		out = append(out, &cp)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) ListAllSessions(ctx context.Context, limit int) ([]*Session, error) {
	if limit <= 0 {
		limit = 20
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Session, len(s.state.Sessions))
	for i, sess := range s.state.Sessions {
		cp := *sess
		out[i] = &cp
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (s *Store) UpdateSession(ctx context.Context, sess *Session) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.findSessionLocked(sess.ID)
	if cur == nil {
		return fmt.Errorf("session not found: %s", sess.ID)
	}
	sess.UpdatedAt = time.Now().UTC()
	cur.Title = sess.Title
	cur.Provider = sess.Provider
	cur.Model = sess.Model
	cur.Archived = sess.Archived
	cur.UpdatedAt = sess.UpdatedAt
	return s.persistLocked()
}

// SetSessionModel records an explicit model choice for the session (for
// example from the /model command) and locks it against default changes.
func (s *Store) SetSessionModel(ctx context.Context, id, provider, modelName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.findSessionLocked(id)
	if cur == nil {
		return nil
	}
	cur.Provider = provider
	cur.Model = modelName
	cur.ModelLocked = true
	cur.UpdatedAt = time.Now().UTC()
	return s.persistLocked()
}

// FollowDefaultModel makes every session use the new global default model
// (clearing explicit /model overrides). Called when the default provider or
// model is changed in configuration, so all channels (web and Telegram)
// switch together.
func (s *Store) FollowDefaultModel(ctx context.Context, provider, modelName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for _, cur := range s.state.Sessions {
		if cur.Provider != provider || cur.Model != modelName || cur.ModelLocked {
			cur.Provider = provider
			cur.Model = modelName
			cur.ModelLocked = false
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return s.persistLocked()
}

// SetSessionModelDefault updates the provider/model shown for a session that
// follows the global default (not locked by an explicit /model choice).
func (s *Store) SetSessionModelDefault(ctx context.Context, id, provider, modelName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.findSessionLocked(id)
	if cur == nil || cur.ModelLocked {
		return nil
	}
	if cur.Provider == provider && cur.Model == modelName {
		return nil
	}
	cur.Provider = provider
	cur.Model = modelName
	cur.UpdatedAt = time.Now().UTC()
	return s.persistLocked()
}

func (s *Store) SetSessionTitle(ctx context.Context, id, title string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.findSessionLocked(id)
	if cur == nil {
		return nil
	}
	cur.Title = title
	cur.UpdatedAt = time.Now().UTC()
	return s.persistLocked()
}

func (s *Store) ArchiveSession(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.findSessionLocked(id)
	if cur == nil {
		return nil
	}
	cur.Archived = true
	cur.UpdatedAt = time.Now().UTC()
	return s.persistLocked()
}

// ArchiveSessionsByChannel archives every active session for a channel.
func (s *Store) ArchiveSessionsByChannel(ctx context.Context, channel string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	count := 0
	for _, sess := range s.state.Sessions {
		if sess.Channel != channel || sess.Archived {
			continue
		}
		sess.Archived = true
		sess.UpdatedAt = now
		count++
	}
	if count == 0 {
		return 0, nil
	}
	if err := s.persistLocked(); err != nil {
		return 0, err
	}
	return count, nil
}

func (s *Store) UnarchiveSession(ctx context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.findSessionLocked(id)
	if cur == nil {
		return nil
	}
	cur.Archived = false
	cur.UpdatedAt = time.Now().UTC()
	return s.persistLocked()
}

func (s *Store) AddMessage(ctx context.Context, msg *Message) (*Message, error) {
	if msg == nil {
		return nil, fmt.Errorf("nil message")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.findSessionLocked(msg.SessionID) == nil {
		return nil, fmt.Errorf("session not found: %s", msg.SessionID)
	}
	now := time.Now().UTC()
	if msg.ID == "" {
		msg.ID = uuid.NewString()
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = now
	}
	if msg.Seq == 0 {
		maxSeq := 0
		for _, m := range s.state.Messages {
			if m.SessionID == msg.SessionID && m.Seq > maxSeq {
				maxSeq = m.Seq
			}
		}
		msg.Seq = maxSeq + 1
	}
	cp := *msg
	if msg.ToolCalls != nil {
		cp.ToolCalls = append([]model.ToolCall(nil), msg.ToolCalls...)
	}
	if msg.Images != nil {
		cp.Images = append([]string(nil), msg.Images...)
	}
	s.state.Messages = append(s.state.Messages, &cp)
	if sess := s.findSessionLocked(msg.SessionID); sess != nil {
		sess.UpdatedAt = now
	}
	if err := s.persistLocked(); err != nil {
		return nil, err
	}
	out := cp
	return &out, nil
}

func (s *Store) sessionMessagesLocked(sessionID string, inContextOnly bool) []*Message {
	var out []*Message
	for _, m := range s.state.Messages {
		if m.SessionID != sessionID {
			continue
		}
		if inContextOnly && !m.InContext {
			continue
		}
		cp := *m
		out = append(out, &cp)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}

func (s *Store) ContextMessages(ctx context.Context, sessionID string) ([]*Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionMessagesLocked(sessionID, true), nil
}

func (s *Store) AllMessages(ctx context.Context, sessionID string) ([]*Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionMessagesLocked(sessionID, false), nil
}

func (s *Store) RecentContextMessages(ctx context.Context, sessionID string, limit int) ([]*Message, error) {
	if limit <= 0 {
		limit = 20
	}
	msgs, _ := s.ContextMessages(ctx, sessionID)
	if len(msgs) > limit {
		msgs = msgs[len(msgs)-limit:]
	}
	return msgs, nil
}

func (s *Store) MessagesByIDs(ctx context.Context, sessionID string, ids []string) ([]*Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var out []*Message
	for _, m := range s.sessionMessagesLocked(sessionID, false) {
		if want[m.ID] {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *Store) MessageAround(ctx context.Context, sessionID, id string, n int) ([]*Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	msgs := s.sessionMessagesLocked(sessionID, false)
	idx := -1
	for i, m := range msgs {
		if m.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, nil
	}
	lo := idx - n
	if lo < 0 {
		lo = 0
	}
	hi := idx + n + 1
	if hi > len(msgs) {
		hi = len(msgs)
	}
	return msgs[lo:hi], nil
}

func (s *Store) MessageRange(ctx context.Context, sessionID string, fromSeq, toSeq, limit int) ([]*Message, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	if toSeq <= 0 {
		toSeq = 1 << 30
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Message
	for _, m := range s.sessionMessagesLocked(sessionID, false) {
		if m.Seq >= fromSeq && m.Seq <= toSeq {
			out = append(out, m)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (s *Store) TailMessages(ctx context.Context, sessionID string, count int) ([]*Message, error) {
	if count <= 0 {
		count = 10
	}
	if count > 20 {
		count = 20
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	all := s.sessionMessagesLocked(sessionID, false)
	active := s.sessionMessagesLocked(sessionID, true)

	hasSummary := false
	for _, m := range active {
		if m.Role == "summary" {
			hasSummary = true
			break
		}
	}
	var pool []*Message
	if !hasSummary {
		pool = all
	} else {
		// Compacted history before the first in-context non-summary message.
		firstActiveSeq := 0
		for _, m := range active {
			if m.Role != "summary" && (firstActiveSeq == 0 || m.Seq < firstActiveSeq) {
				firstActiveSeq = m.Seq
			}
		}
		for _, m := range all {
			if firstActiveSeq > 0 {
				if m.Seq < firstActiveSeq {
					pool = append(pool, m)
				}
			} else if m.Role != "summary" {
				pool = append(pool, m)
			}
		}
	}
	if len(pool) > count {
		pool = pool[len(pool)-count:]
	}
	return pool, nil
}

func (s *Store) SearchMessages(ctx context.Context, sessionID, query string, limit int) ([]*Message, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 20 {
		limit = 20
	}
	msgs, _ := s.AllMessages(ctx, sessionID)
	byID := map[string]*Message{}
	var docs []memory.TextDoc
	for _, m := range msgs {
		if m.Role != "user" && m.Role != "assistant" && m.Role != "summary" {
			continue
		}
		if strings.TrimSpace(m.Content) == "" {
			continue
		}
		byID[m.ID] = m
		docs = append(docs, memory.TextDoc{ID: m.ID, Text: m.Content})
	}
	matches := memory.RankText(query, docs)
	out := make([]*Message, 0, min(limit, len(matches)))
	for _, match := range matches {
		m := byID[match.ID]
		if m == nil {
			continue
		}
		out = append(out, m)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// Compact marks active messages out of context (keeping the last keepLast
// non-summary, non-leading-tool messages when keepLast > 0) and inserts a
// summary message as the new first active message.
func (s *Store) Compact(ctx context.Context, sessionID, summary string, keepLast int) (*Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.findSessionLocked(sessionID) == nil {
		return nil, fmt.Errorf("session not found: %s", sessionID)
	}
	active := s.sessionMessagesLocked(sessionID, true)
	var keep []*Message
	if keepLast > 0 {
		start := len(active) - keepLast
		if start < 0 {
			start = 0
		}
		keep = append(keep, active[start:]...)
		for len(keep) > 0 && (keep[0].Role == "tool" || keep[0].Role == "summary") {
			keep = keep[1:]
		}
	}
	keepIDs := map[string]bool{}
	for _, m := range keep {
		keepIDs[m.ID] = true
	}
	for _, m := range s.state.Messages {
		if m.SessionID == sessionID && m.InContext && !keepIDs[m.ID] {
			m.InContext = false
		}
	}
	minSeq := 0
	for _, m := range s.state.Messages {
		if m.SessionID == sessionID && m.InContext && (minSeq == 0 || m.Seq < minSeq) {
			minSeq = m.Seq
		}
	}
	seq := 0
	if minSeq <= 0 {
		seq = minSeq - 1
	}
	now := time.Now().UTC()
	msg := &Message{
		ID:        uuid.NewString(),
		SessionID: sessionID,
		Seq:       seq,
		Role:      "summary",
		Content:   summary,
		InContext: true,
		CreatedAt: now,
	}
	s.state.Messages = append(s.state.Messages, msg)
	if sess := s.findSessionLocked(sessionID); sess != nil {
		sess.UpdatedAt = now
	}
	if err := s.persistLocked(); err != nil {
		return nil, err
	}
	cp := *msg
	return &cp, nil
}

func (s *Store) ActiveSessionIDs(ctx context.Context) (map[string]bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]bool{}
	for _, sess := range s.state.Sessions {
		if !sess.Archived {
			out[sess.ID] = true
		}
	}
	return out, nil
}
