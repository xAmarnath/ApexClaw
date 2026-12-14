package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"apexclaw/model"
)

var errTelegramTaskCanceled = errors.New("Telegram task canceled")

const (
	telegramTaskStarted = "__TASK_STARTED__"
	telegramTaskSteered = "__TASK_STEERED__"
)

type followupInput struct {
	text  string
	files []model.ZAIFile
}

// Protected by AgentSession.mu. The original turn owns history and tool
// execution; later messages change its input rather than starting another actor.
type activeTurn struct {
	accepting  bool
	canceled   bool
	senderID   string
	startedAt  time.Time
	running    []telegramProgressStep
	completed  int
	pending    []followupInput
	workCancel context.CancelFunc
	cancel     context.CancelCauseFunc
	done       chan struct{}
}

func (s *AgentSession) RunStreamWithFiles(ctx context.Context, senderID, text string, files []model.ZAIFile, onChunk func(string)) (string, error) {
	if s.platform != "telegram" {
		return s.runStreamWithFiles(ctx, senderID, text, files, onChunk, nil)
	}
	return s.runTelegramTurn(ctx, senderID, text, files, onChunk, func(string) bool { return true })
}

func (s *AgentSession) runTelegramInput(ctx context.Context, senderID, text string, files []model.ZAIFile, onChunk func(string)) (string, error) {
	input := getTelegramContext(senderID)
	return s.runTelegramTurn(ctx, senderID, text, files, onChunk, func(activeID string) bool {
		return telegramFollowsActive(input, activeID)
	})
}

func telegramFollowsActive(input map[string]any, activeID string) bool {
	if input["explicit_followup"] == true {
		return true
	}
	source := getTelegramContext(activeID)
	peer, ok := input["telegram_peer_id"].(int64)
	if !ok || peer == 0 || source["telegram_peer_id"] != peer || input["topic_id"] != source["topic_id"] {
		return false
	}
	// In a direct chat, the next message continues the current task.
	if input["is_private_chat"] == true {
		return true
	}
	reply, _ := input["reply_id"].(int64)
	return reply > 0 && (source["msg_id"] == reply || input["reply_to_apexclaw"] == true)
}

// Guest queries need a fast inline response only when they own a new turn.
// Merge explicit corrections before publishing any placeholder.
func (s *AgentSession) joinTelegramInput(senderID, text string) (<-chan struct{}, bool) {
	input := getTelegramContext(senderID)
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := s.activeTurn
	if turn == nil || !turn.accepting || !telegramFollowsActive(input, turn.senderID) {
		return nil, false
	}
	turn.merge(text, nil)
	return turn.done, true
}

func (t *activeTurn) merge(text string, files []model.ZAIFile) {
	t.pending = append(t.pending, followupInput{text: text, files: append([]model.ZAIFile(nil), files...)})
	if t.workCancel != nil {
		t.workCancel()
	}
}

// Once cancellation is accepted, new input must start a fresh turn.
func (s *AgentSession) cancelTelegramTurn(requestID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn := s.activeTurn
	if turn == nil || !turn.accepting || (requestID != "" && turn.senderID != requestID) {
		return false
	}
	turn.accepting = false
	turn.canceled = true
	turn.cancel(errTelegramTaskCanceled)
	return true
}

func hasTelegramFollowupPrefix(text string) bool {
	text = strings.ToLower(strings.TrimSpace(text))
	return strings.HasPrefix(text, "follow-up:") || strings.HasPrefix(text, "follow up:")
}

func (s *AgentSession) runTelegramTurn(ctx context.Context, senderID, text string, files []model.ZAIFile, onChunk func(string), canJoin func(string) bool) (string, error) {
	ctx = withTelegramDeliveries(ctx)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.mu.Lock()
	turn := s.activeTurn
	if turn != nil && turn.accepting && canJoin(turn.senderID) {
		turn.merge(text, files)
		s.mu.Unlock()
		if onChunk != nil {
			onChunk("__FOLLOWUP__\n")
		}
		// The caller owns any temporary files used by the active turn.
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-turn.done:
			return "", nil
		}
	}
	if !s.turnMu.TryLock() {
		s.mu.Unlock()
		if err := s.turnMu.Acquire(ctx, func(position int) {
			if onChunk != nil {
				onChunk(fmt.Sprintf("__QUEUED:%d__\n", position))
			}
		}); err != nil {
			if errors.Is(err, ErrQueueCleared) {
				return "Removed from the queue.", nil
			}
			return "", err
		}
		s.mu.Lock()
	}
	turnCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	turn = &activeTurn{accepting: true, senderID: senderID, startedAt: time.Now(), cancel: cancel, done: make(chan struct{})}
	s.activeTurn = turn
	s.mu.Unlock()
	if onChunk != nil {
		onChunk(telegramTaskStarted)
	}
	recordProgress := func(chunk string) {
		s.updateTelegramTaskProgress(turn, chunk)
		if onChunk != nil {
			onChunk(chunk)
		}
	}
	for {
		result, err := s.runStreamWithFiles(turnCtx, senderID, text, files, recordProgress, turn)
		s.mu.Lock()
		// Consume input that arrived during finalization before releasing the
		// conversation to the next queued request.
		if turnCtx.Err() == nil && len(turn.pending) > 0 {
			text, files = "", nil
			for _, input := range turn.pending {
				text += "\n[Follow-up]\n" + input.text
				files = append(files, input.files...)
			}
			turn.pending = nil
			s.mu.Unlock()
			continue
		}
		turn.accepting = false
		s.activeTurn = nil
		close(turn.done)
		s.turnMu.Unlock()
		cause := context.Cause(turnCtx)
		s.mu.Unlock()
		if cause == errTelegramTaskCanceled {
			return "", cause
		}
		return result, err
	}
}

func (s *AgentSession) hasPendingFollowups() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeTurn != nil && len(s.activeTurn.pending) > 0
}

func (s *AgentSession) updateTelegramTaskProgress(turn *activeTurn, chunk string) {
	id, label, started, ok := telegramProgressEvent(chunk)
	if !ok && chunk != telegramTaskSteered {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if chunk == telegramTaskSteered {
		turn.running = nil
	} else if started {
		turn.running = append(turn.running, telegramProgressStep{id: id, label: telegramToolActivity(label)})
	} else {
		before := len(turn.running)
		turn.running = slices.DeleteFunc(turn.running, func(step telegramProgressStep) bool { return step.id == id })
		if len(turn.running) < before {
			turn.completed++
		}
	}
}
