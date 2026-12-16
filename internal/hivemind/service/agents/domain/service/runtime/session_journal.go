package runtime

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/llmstream"
	"github.com/kiosk404/echoryn/internal/hivemind/runtime/sessionlog"
	"github.com/kiosk404/echoryn/internal/hivemind/service/agents/domain/entity"
	"github.com/kiosk404/echoryn/pkg/logger"
)

// sessionJournal is a best-effort dual-write of the conversation into an
// append-only sessionlog JSONL file while the legacy Session.Messages path
// remains the source of truth.
//
// At the end of a successful turn the journal derives the model-visible history
// from its own log and compares it with Session.Messages. A mismatch is logged,
// never fatal: the point of this phase is to prove the two representations
// agree before traffic is switched.
//
// A nil *sessionJournal is valid and every method is a no-op, so callers do not
// need to branch on whether journaling is enabled.
type sessionJournal struct {
	mu    sync.Mutex
	log   *sessionlog.Log
	store *sessionlog.Store
	turn  int
}

// openSessionJournal loads or creates the journal for a session. Existing
// session history is replayed into a fresh log so the first reconciled turn
// covers the whole conversation, not only the messages written after rollout.
func openSessionJournal(dir, sessionID string, seed []*entity.Message) *sessionJournal {
	if dir == "" || sessionID == "" {
		return nil
	}

	store := sessionlog.NewStore(filepath.Join(dir, safeSessionFileName(sessionID)+".jsonl"))
	var log *sessionlog.Log

	events, err := store.Load()
	if err == nil {
		rebuilt, buildErr := sessionlog.NewLogFrom(events)
		if buildErr == nil {
			log = rebuilt
		} else {
			logger.Warn("[SessionLog] %s: invalid log, starting a fresh one: %v", sessionID, buildErr)
		}
	}

	if log == nil {
		log = sessionlog.NewLog()
		for _, msg := range seed {
			if err := appendSeedEvent(log, msg); err != nil {
				logger.Warn("[SessionLog] %s: seed message: %v", sessionID, err)
			}
		}
	}

	return &sessionJournal{log: log, store: store, turn: log.TurnCount()}
}

// beginTurn opens a turn and records the input. Trigger runs deliberately do not
// record their synthetic input because the legacy path does not persist it.
func (j *sessionJournal) beginTurn(input string, isTrigger bool) {
	if j == nil {
		return
	}

	j.mu.Lock()
	j.turn++
	turn := j.turn
	j.mu.Unlock()

	j.append(sessionlog.TurnStart, sessionlog.TurnRef{Turn: turn})
	if !isTrigger {
		j.append(sessionlog.UserMessage, sessionlog.MessageData{
			Message: llmstream.Text(llmstream.RoleUser, input),
		})
	}
}

// recordMessages records messages in the order the legacy path appends them.
// Assistant messages additionally emit one tool/call event per call so the log
// can verify call/result pairing.
func (j *sessionJournal) recordMessages(msgs []*entity.Message) {
	if j == nil {
		return
	}
	for _, msg := range msgs {
		if msg == nil {
			continue
		}
		if msg.Role == entity.RoleAssistant {
			m, _ := toLLMStreamMessage(msg)
			j.append(sessionlog.AssistantMessage, sessionlog.AssistantData{Message: m})
			for _, tc := range msg.ToolCalls {
				if tc == nil {
					continue
				}
				j.append(sessionlog.ToolCall, sessionlog.ToolCallData{
					CallID: tc.ID,
					Name:   tc.Name,
					Args:   json.RawMessage(tc.Arguments),
				})
			}
			continue
		}
		if typ, data, ok := journalEvent(msg); ok {
			j.append(typ, data)
		}
	}
}

// recordAssistant records the final assistant message and its accounting.
func (j *sessionJournal) recordAssistant(content, model string, usage *entity.TokenUsage) {
	if j == nil {
		return
	}

	var u *llmstream.Usage
	if usage != nil {
		u = &llmstream.Usage{
			PromptTokens:     int(usage.PromptTokens),
			CompletionTokens: int(usage.CompletionTokens),
			TotalTokens:      int(usage.TotalTokens),
		}
	}

	j.append(sessionlog.AssistantMessage, sessionlog.AssistantData{
		Message: llmstream.Text(llmstream.RoleAssistant, content),
		Model:   model,
		Usage:   u,
	})
}

// recordAttempt records a failed run. Attempts never enter derived history.
func (j *sessionJournal) recordAttempt(err error) {
	if j == nil || err == nil {
		return
	}
	j.append(sessionlog.AssistantAttempt, sessionlog.AttemptData{Failure: err.Error()})
}

// endTurn closes the current turn.
func (j *sessionJournal) endTurn(reason string) {
	if j == nil {
		return
	}

	j.mu.Lock()
	turn := j.turn
	j.mu.Unlock()

	j.append(sessionlog.TurnEnd, sessionlog.TurnEndData{Turn: turn, Reason: reason})
}

// reconcile compares the derived history with the persisted session. It returns
// an error describing the first divergence; callers log it and continue.
func (j *sessionJournal) reconcile(msgs []*entity.Message) error {
	if j == nil {
		return nil
	}

	derived, err := sessionlog.DeriveMessages(j.log.Events())
	if err != nil {
		return fmt.Errorf("derive messages: %w", err)
	}

	want := make([]llmstream.Message, 0, len(msgs))
	for _, msg := range msgs {
		if m, ok := toLLMStreamMessage(msg); ok {
			want = append(want, m)
		}
	}

	if len(derived) != len(want) {
		return fmt.Errorf("derived %d messages, session has %d", len(derived), len(want))
	}
	for i := range want {
		if err := compareMessage(i, derived[i], want[i]); err != nil {
			return err
		}
	}
	return nil
}

// persist writes the whole log atomically. A failure only disables future
// reconciliation for this session; it never affects the run.
func (j *sessionJournal) persist() {
	if j == nil {
		return
	}
	if err := j.store.Save(j.log.Events()); err != nil {
		logger.Warn("[SessionLog] persist %s: %v", j.store.Path(), err)
	}
}

func (j *sessionJournal) append(typ sessionlog.EventType, data any) {
	if _, err := j.log.Append(typ, data); err != nil {
		logger.Warn("[SessionLog] append %s: %v", typ, err)
	}
}

func appendSeedEvent(log *sessionlog.Log, msg *entity.Message) error {
	if log == nil || msg == nil {
		return nil
	}

	if msg.Role == entity.RoleAssistant {
		m, _ := toLLMStreamMessage(msg)
		if _, err := log.Append(sessionlog.AssistantMessage, sessionlog.AssistantData{Message: m}); err != nil {
			return err
		}
		for _, tc := range msg.ToolCalls {
			if tc == nil {
				continue
			}
			if _, err := log.Append(sessionlog.ToolCall, sessionlog.ToolCallData{
				CallID: tc.ID,
				Name:   tc.Name,
				Args:   json.RawMessage(tc.Arguments),
			}); err != nil {
				return err
			}
		}
		return nil
	}

	typ, data, ok := journalEvent(msg)
	if !ok {
		return nil
	}
	_, err := log.Append(typ, data)
	return err
}

func journalEvent(msg *entity.Message) (sessionlog.EventType, any, bool) {
	if msg == nil {
		return "", nil, false
	}

	switch msg.Role {
	case entity.RoleSystem:
		return sessionlog.SystemMessage, sessionlog.MessageData{
			Message: llmstream.Text(llmstream.RoleSystem, msg.Content),
		}, true

	case entity.RoleUser:
		return sessionlog.UserMessage, sessionlog.MessageData{
			Message: llmstream.Text(llmstream.RoleUser, msg.Content),
		}, true

	case entity.RoleTool:
		return sessionlog.ToolResult, sessionlog.ToolResultData{
			CallID:  msg.ToolCallID,
			Name:    msg.Name,
			Content: msg.Content,
		}, true
	}

	return "", nil, false
}

func toLLMStreamMessage(msg *entity.Message) (llmstream.Message, bool) {
	if msg == nil {
		return llmstream.Message{}, false
	}

	switch msg.Role {
	case entity.RoleSystem:
		return llmstream.Text(llmstream.RoleSystem, msg.Content), true
	case entity.RoleUser:
		return llmstream.Text(llmstream.RoleUser, msg.Content), true
	case entity.RoleTool:
		return llmstream.ToolResult(msg.ToolCallID, msg.Name, msg.Content, false), true
	case entity.RoleAssistant:
		blocks := make([]llmstream.Block, 0, len(msg.ToolCalls)+2)
		if msg.Content != "" {
			blocks = append(blocks, llmstream.Block{Type: llmstream.BlockText, Text: msg.Content})
		}
		if msg.ReasoningContent != "" {
			blocks = append(blocks, llmstream.Block{Type: llmstream.BlockReasoning, Text: msg.ReasoningContent})
		}
		for _, tc := range msg.ToolCalls {
			if tc == nil {
				continue
			}
			blocks = append(blocks, llmstream.Block{
				Type:     llmstream.BlockToolCall,
				ToolCall: &llmstream.ToolCall{ID: tc.ID, Name: tc.Name, Args: json.RawMessage(tc.Arguments)},
			})
		}
		return llmstream.Message{Role: llmstream.RoleAssistant, Blocks: blocks}, true
	}

	return llmstream.Message{}, false
}

func compareMessage(i int, got, want llmstream.Message) error {
	if got.Role != want.Role {
		return fmt.Errorf("message %d: role %q != %q", i, got.Role, want.Role)
	}
	if got.Text() != want.Text() {
		return fmt.Errorf("message %d: text %q != %q", i, truncate(got.Text()), truncate(want.Text()))
	}
	if got.ToolCallID != want.ToolCallID {
		return fmt.Errorf("message %d: tool_call_id %q != %q", i, got.ToolCallID, want.ToolCallID)
	}

	gotCalls, wantCalls := got.ToolCalls(), want.ToolCalls()
	if len(gotCalls) != len(wantCalls) {
		return fmt.Errorf("message %d: %d tool calls != %d", i, len(gotCalls), len(wantCalls))
	}
	for k := range wantCalls {
		if gotCalls[k].ID != wantCalls[k].ID || gotCalls[k].Name != wantCalls[k].Name {
			return fmt.Errorf("message %d: tool call %d %q/%q != %q/%q", i, k,
				gotCalls[k].ID, gotCalls[k].Name, wantCalls[k].ID, wantCalls[k].Name)
		}
	}
	return nil
}

func truncate(s string) string {
	const limit = 120
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "..."
}

func safeSessionFileName(id string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '-', r == '_', r == '.':
			return r
		default:
			return '_'
		}
	}, id)
}
