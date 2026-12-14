package core

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"apexclaw/model"
	"apexclaw/tools"
)

type steeringModel struct {
	entered chan struct{}
	calls   int
	history []model.Message
	files   []model.ZAIFile
}

func (m *steeringModel) AttachZAIFile(f model.ZAIFile) { m.files = append(m.files, f) }
func (m *steeringModel) Send(ctx context.Context, _ string, history []model.Message) (model.Message, error) {
	m.calls++
	if m.calls == 1 {
		close(m.entered)
		<-ctx.Done()
		// A provider can finish just as cancellation arrives: stale tool calls
		// must be discarded even if the provider returns success.
		return model.Message{Content: `<tool_calls>[{"name":"stale","args":{}}]</tool_calls>`}, nil
	}
	m.history = append([]model.Message(nil), history...)
	return model.Message{Content: "Applied the follow-up."}, nil
}

func TestFollowupInterruptsModelAndPreservesAttachments(t *testing.T) {
	t.Setenv("APEXCLAW_SKILLS_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var stale atomic.Int32
	s := testExecutor(&tools.ToolDef{Name: "stale", Execute: func(map[string]any) string { stale.Add(1); return "bad" }})
	fake := &steeringModel{entered: make(chan struct{})}
	s.client, s.platform, s.dynamicMaxIter = fake, "telegram", 3
	s.history = []model.Message{{Role: "system", Content: "test"}}
	first := make(chan error, 1)
	go func() { _, err := s.RunStream(ctx, "owner:first", "original task", nil); first <- err }()
	select {
	case <-fake.entered:
	case <-ctx.Done():
		t.Fatal("model never started")
	}
	var chunks strings.Builder
	joinedReply, err := s.RunStreamWithFiles(ctx, "owner:second", "use the corrected URL", []model.ZAIFile{{FileName: "followup.pdf"}}, func(c string) { chunks.WriteString(c) })
	if err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if joinedReply != "" || chunks.String() != "__FOLLOWUP__\n" {
		t.Fatalf("unexpected follow-up events: %q", chunks.String())
	}
	if stale.Load() != 0 || fake.calls != 2 || len(fake.files) != 1 {
		t.Fatal("stale call executed or follow-up attachment lost")
	}
	if len(fake.history) < 3 || !strings.Contains(fake.history[len(fake.history)-1].Content, "corrected URL") {
		t.Fatal("missing follow-up history", fake.history)
	}
	if s.IsBusy() {
		t.Fatal("session remained busy")
	}
}

func TestFollowupSkipsRemainingTools(t *testing.T) {
	t.Setenv("APEXCLAW_SKILLS_DIR", t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	var stale atomic.Int32
	s := testExecutor(
		&tools.ToolDef{Name: "slow", Execute: func(map[string]any) string { close(started); <-release; return "completed" }},
		&tools.ToolDef{Name: "stale", Execute: func(map[string]any) string { stale.Add(1); return "bad" }},
	)
	fake := &scriptedModel{replies: []string{`<tool_calls>[{"name":"slow","args":{}},{"name":"stale","args":{}}]</tool_calls>`, "Applied the correction."}}
	s.client, s.platform, s.dynamicMaxIter = fake, "telegram", 3
	s.history = []model.Message{{Role: "system", Content: "test"}}
	first := make(chan error, 1)
	go func() { _, err := s.RunStream(ctx, "owner:first", "initial", nil); first <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("tool never started")
	}
	second := make(chan error, 1)
	ack := make(chan struct{})
	go func() {
		_, err := s.RunStream(ctx, "owner:second", "skip remaining steps", func(c string) {
			if c == "__FOLLOWUP__\n" {
				close(ack)
			}
		})
		second <- err
	}()
	select {
	case <-ack:
	case <-ctx.Done():
		close(release)
		t.Fatal("no immediate follow-up acknowledgement")
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if stale.Load() != 0 {
		t.Fatal("outdated next tool ran")
	}
}
