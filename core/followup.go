package core

import (
	"context"
	"strings"

	"apexclaw/model"
)

type followupInput struct {
	text  string
	files []model.ZAIFile
}

// Protected by AgentSession.mu. The original turn owns history and tool
// execution; later messages change its input rather than starting another actor.
type activeTurn struct {
	accepting   bool
	senderID    string
	pending     []followupInput
	modelCancel context.CancelFunc
	done        chan struct{}
}

func (s *AgentSession) RunStreamWithFiles(ctx context.Context, senderID, text string, files []model.ZAIFile, onChunk func(string)) (string, error) {
	if s.platform != "telegram" {
		return s.runStreamWithFiles(ctx, senderID, text, files, onChunk, nil)
	}
	return s.runTelegramTurn(ctx, senderID, text, files, onChunk, func(string) bool { return true })
}

// Normal Telegram messages are separate requests. Only a reply to the active
// request's source message, or an explicitly labeled follow-up, changes it.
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
	reply, ok := input["reply_id"].(int64)
	if !ok || reply <= 0 {
		return false
	}
	source := getTelegramContext(activeID)
	peer, ok := input["telegram_peer_id"].(int64)
	return ok && peer != 0 && source["telegram_peer_id"] == peer && source["msg_id"] == reply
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
	if t.modelCancel != nil {
		t.modelCancel()
	}
}

func hasTelegramFollowupPrefix(text string) bool {
	text = strings.ToLower(strings.TrimSpace(text))
	return strings.HasPrefix(text, "follow-up:") || strings.HasPrefix(text, "follow up:")
}

func (s *AgentSession) runTelegramTurn(ctx context.Context, senderID, text string, files []model.ZAIFile, onChunk func(string), canJoin func(string) bool) (string, error) {
	ctx = withTelegramDeliveries(ctx)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		s.mu.Lock()
		turn := s.activeTurn
		if turn != nil {
			joined := turn.accepting && canJoin(turn.senderID)
			if joined {
				turn.merge(text, files)
			}
			s.mu.Unlock()
			if joined && onChunk != nil {
				onChunk("__FOLLOWUP__\n")
			}
			// Keep temporary attachments and Telegram context alive until the
			// original task finishes. Only its owner delivers an answer or error.
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-turn.done:
			}
			if joined {
				return "", nil
			}
			continue
		}
		turn = &activeTurn{accepting: true, senderID: senderID, done: make(chan struct{})}
		s.activeTurn = turn
		s.mu.Unlock()
		for {
			result, err := s.runStreamWithFiles(ctx, senderID, text, files, onChunk, turn)
			s.mu.Lock()
			// A follow-up can race with an error/step-limit summary. Never
			// silently drop input that joined before finalization.
			if err == nil && ctx.Err() == nil && len(turn.pending) > 0 {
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
			s.mu.Unlock()
			return result, err
		}
	}
}

func (s *AgentSession) hasPendingFollowups() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeTurn != nil && len(s.activeTurn.pending) > 0
}
