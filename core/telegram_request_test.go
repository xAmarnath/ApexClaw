package core

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"apexclaw/model"
	"github.com/xAmarnath/gogram/telegram"
)

type waitingTelegramContext struct {
	context.Context
	waited chan struct{}
	once   sync.Once
}

func (c *waitingTelegramContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waited) })
	return c.Context.Done()
}

type queuedTelegramModel struct {
	started chan struct{}
	release chan struct{}
	calls   int
}

func (*queuedTelegramModel) AttachZAIFile(model.ZAIFile) {}
func (m *queuedTelegramModel) Send(ctx context.Context, _ string, history []model.Message) (model.Message, error) {
	m.calls++
	if m.calls == 1 {
		close(m.started)
		select {
		case <-ctx.Done():
			return model.Message{}, ctx.Err()
		case <-m.release:
			return model.Message{Content: "First reply"}, nil
		}
	}
	return model.Message{Content: "Second reply"}, nil
}

func TestSeparateTelegramRequestsReceiveExactlyOneAnswerEach(t *testing.T) {
	for _, guest := range []bool{false, true} {
		name := "regular"
		if guest {
			name = "guest"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("APEXCLAW_SKILLS_DIR", t.TempDir())
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			waiting := &waitingTelegramContext{Context: ctx, waited: make(chan struct{})}
			fake := &queuedTelegramModel{started: make(chan struct{}), release: make(chan struct{})}
			agent := testExecutor()
			agent.platform, agent.client, agent.dynamicMaxIter = "telegram", fake, 3
			agent.history = []model.Message{{Role: "system", Content: "test"}}
			setTelegramContext(name+":first", map[string]any{"telegram_peer_id": int64(-1000000000007), "msg_id": int64(71), "guest_chat": guest})
			setTelegramContext(name+":second", map[string]any{"telegram_peer_id": int64(-1000000000007), "msg_id": int64(72), "guest_chat": guest})
			defer deleteTelegramContext(name + ":first")
			defer deleteTelegramContext(name + ":second")
			type result struct {
				text   string
				events []string
				err    error
			}
			run := func(runCtx context.Context, id string, resultCh chan<- result) {
				var events []string
				text, err := agent.runTelegramInput(runCtx, id, "same message text", nil, func(chunk string) { events = append(events, chunk) })
				resultCh <- result{text, events, err}
			}
			first, second := make(chan result, 1), make(chan result, 1)
			go run(ctx, name+":first", first)
			select {
			case <-fake.started:
			case <-ctx.Done():
				t.Fatal("first request did not start")
			}
			go run(waiting, name+":second", second)
			select {
			case <-waiting.waited:
			case <-ctx.Done():
				t.Fatal("second request did not wait")
			}
			close(fake.release)
			for i, ch := range []chan result{first, second} {
				got := <-ch
				want := []string{"First reply", "Second reply"}[i]
				if got.err != nil || got.text != want || len(got.events) != 1 || got.events[0] != want {
					t.Fatalf("request %d produced %q, events %v, error %v", i+1, got.text, got.events, got.err)
				}
			}
		})
	}
}

func TestExplicitTelegramReplyCanSteerWithoutExtraAnswer(t *testing.T) {
	t.Setenv("APEXCLAW_SKILLS_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	fake := &steeringModel{entered: make(chan struct{})}
	s := testExecutor()
	s.platform, s.client, s.dynamicMaxIter = "telegram", fake, 3
	s.history = []model.Message{{Role: "system", Content: "test"}}
	setTelegramContext("explicit:first", map[string]any{"telegram_peer_id": int64(81), "msg_id": int64(10)})
	setTelegramContext("explicit:second", map[string]any{"telegram_peer_id": int64(81), "msg_id": int64(11), "reply_id": int64(10)})
	defer deleteTelegramContext("explicit:first")
	defer deleteTelegramContext("explicit:second")
	first := make(chan string, 1)
	go func() { answer, _ := s.runTelegramInput(ctx, "explicit:first", "original", nil, nil); first <- answer }()
	select {
	case <-fake.entered:
	case <-ctx.Done():
		t.Fatal("first request did not start")
	}
	text, err := s.runTelegramInput(ctx, "explicit:second", "use the corrected URL", nil, nil)
	if err != nil || text != "" || <-first != "Applied the follow-up." {
		t.Fatalf("steering produced an extra answer: %q %v", text, err)
	}
}

func TestGuestFollowupJoinsBeforePublishingAnInlineReply(t *testing.T) {
	t.Setenv("APEXCLAW_SKILLS_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	fake := &steeringModel{entered: make(chan struct{})}
	s := testExecutor()
	s.platform, s.client, s.dynamicMaxIter = "telegram", fake, 3
	s.history = []model.Message{{Role: "system", Content: "test"}}
	setTelegramContext("explicit:first", map[string]any{"telegram_peer_id": int64(81), "msg_id": int64(10)})
	setTelegramContext("explicit:second", map[string]any{"telegram_peer_id": int64(81), "msg_id": int64(11), "reply_id": int64(10)})
	defer deleteTelegramContext("explicit:first")
	defer deleteTelegramContext("explicit:second")
	first := make(chan string, 1)
	go func() { answer, _ := s.runTelegramInput(ctx, "explicit:first", "original", nil, nil); first <- answer }()
	select {
	case <-fake.entered:
	case <-ctx.Done():
		t.Fatal("first request did not start")
	}
	done, joined := s.joinTelegramInput("explicit:second", "use the corrected URL")
	if !joined {
		t.Fatal("guest follow-up would publish a second inline message")
	}
	<-done
	if <-first != "Applied the follow-up." {
		t.Fatal("active task did not receive the guest correction")
	}
}

func TestTelegramLongRepliesStillUseChatMessages(t *testing.T) {
	chunks := splitTelegramHTML(telegramHTML(strings.Repeat("line of text\n", 450)), 3800)
	if len(chunks) < 2 {
		t.Fatal("long answer was not split")
	}
	original := &telegram.SendOptions{ReplyID: 71, RandomID: 100}
	ids := map[int64]bool{}
	for i := range chunks {
		opts := telegramTextPartOptions(original, i, len(chunks))
		if opts.ReplyID != 71 || opts.RandomID == 0 || ids[opts.RandomID] ||
			telegramTextPartOptions(original, i, len(chunks)).RandomID != opts.RandomID {
			t.Fatalf("unstable, duplicate or incorrectly addressed message part: %+v", opts)
		}
		ids[opts.RandomID] = true
	}
}
