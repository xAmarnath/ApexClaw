package core

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	telegramProgressInterval  = 4 * time.Second
	telegramHeartbeatInterval = 30 * time.Second
)

type telegramProgressStep struct {
	id, label, phase string
	since            time.Time
}

// Progress owns an optional editable message. Finish waits for any edit
// already in flight, so a late timer can never overwrite the final answer.
type telegramProgress struct {
	mu                                  sync.Mutex
	timer                               *time.Timer
	closed, shown                       bool
	ackAt, earliest                     time.Time
	startedAt, scheduledAt, heartbeatAt time.Time
	heartbeatInterval                   time.Duration
	firstDelay, interval                time.Duration
	write                               func(string) error
	running                             []telegramProgressStep
	shownLabels                         map[string]bool
}

func newTelegramProgress(firstDelay, interval time.Duration, write func(string) error) *telegramProgress {
	return &telegramProgress{
		firstDelay: firstDelay, interval: interval, write: write,
		startedAt: time.Now(), heartbeatInterval: telegramHeartbeatInterval,
		shownLabels: make(map[string]bool),
	}
}

func (p *telegramProgress) startAfter(delay time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ackAt = time.Now().Add(delay)
	p.schedule()
}

func (p *telegramProgress) acknowledge() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.shown = true
	p.recordUpdate()
	p.schedule()
}

func (p *telegramProgress) observe(chunk string) {
	raw, started := strings.CutPrefix(chunk, "__TOOL_CALL:")
	if !started {
		var finished bool
		raw, finished = strings.CutPrefix(chunk, "__TOOL_RESULT:")
		if !finished {
			return
		}
	}
	id, label, ok := telegramToolProgressEvent(raw)
	if !ok {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return
	}

	if started {
		phase := telegramProgressPhase(label)
		if phase == "" && (isTGSendTool(label) || telegramToolActivity(label) == telegramUnknownActivity) {
			return
		}
		if p.heartbeatAt.IsZero() {
			p.heartbeatAt = time.Now().Add(p.heartbeatInterval)
		}
		p.running = append(p.running, telegramProgressStep{id: id, label: label, phase: phase, since: time.Now()})
	} else {
		p.running = slices.DeleteFunc(p.running, func(step telegramProgressStep) bool { return step.id == id })
		if len(p.running) == 0 && !p.shown {
			p.heartbeatAt = time.Time{}
		}
	}
	p.schedule()
}

func telegramToolProgressEvent(raw string) (id, label string, ok bool) {
	raw = strings.TrimSuffix(raw, "__\n")
	delimiter := "\x1f"
	if !strings.Contains(raw, delimiter) {
		delimiter = "|"
	}
	id, rest, ok := strings.Cut(raw, delimiter)
	label, _, _ = strings.Cut(rest, delimiter)
	return id, label, ok && id != ""
}

// Only the opening update can describe routine investigation. Distinct
// targets in a substantive phase can each become a milestone.
func telegramProgressPhase(label string) string {
	if telegramToolActivity(label) == telegramUnknownActivity {
		return ""
	}
	switch {
	case strings.HasPrefix(label, "Installing "):
		return "install"
	case strings.HasPrefix(label, "Building "), strings.HasPrefix(label, "Compiling "), strings.HasPrefix(label, "Assembling "):
		return "build"
	case strings.HasPrefix(label, "Running ") && (strings.HasSuffix(label, " tests.") || strings.Contains(label, " tests for ")):
		return "test"
	case strings.HasPrefix(label, "Starting "):
		return "deploy"
	case strings.HasPrefix(label, "Downloading "), strings.HasPrefix(label, "Fetching "):
		return "download"
	case strings.HasPrefix(label, "Decompiling "), strings.HasPrefix(label, "Unpacking "):
		return "extract"
	case strings.HasPrefix(label, "Updating "):
		return "edit"
	case strings.HasPrefix(label, "Checking the file checksum"):
		return "verify"
	case strings.HasPrefix(label, "Reading "), strings.HasPrefix(label, "Searching "), strings.HasPrefix(label, "Checking "), strings.HasPrefix(label, "Inspecting "):
		return "inspect"
	default:
		return ""
	}
}

func (p *telegramProgress) next() (telegramProgressStep, time.Time) {
	for _, step := range p.running {
		if step.phase == "" || p.shownLabels[step.label] || (step.phase == "inspect" && len(p.shownLabels) > 0) {
			continue
		}
		return step, maxTime(p.earliest, step.since.Add(p.firstDelay))
	}
	if !p.shown && !p.ackAt.IsZero() && (p.heartbeatAt.IsZero() || p.ackAt.Before(p.heartbeatAt)) {
		return telegramProgressStep{label: "Thinking..."}, p.ackAt
	}
	if !p.heartbeatAt.IsZero() && (p.shown || len(p.running) > 0) {
		label := "Still working on your request."
		if len(p.running) > 0 {
			label = p.running[0].label
		}
		elapsed := time.Since(p.startedAt).Truncate(time.Second)
		return telegramProgressStep{label: fmt.Sprintf("%s Elapsed: %s.", label, elapsed)}, p.heartbeatAt
	}
	return telegramProgressStep{}, time.Time{}
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// Call with p.mu held. A new milestone may move a pending heartbeat earlier.
func (p *telegramProgress) schedule() {
	if p.closed {
		return
	}
	_, at := p.next()
	if at.IsZero() {
		return
	}
	if p.timer == nil {
		p.scheduledAt = at
		p.timer = time.AfterFunc(time.Until(at), p.flush)
	} else if at.Before(p.scheduledAt) && p.timer.Stop() {
		p.scheduledAt = at
		p.timer.Reset(time.Until(at))
	}
}

func (p *telegramProgress) recordUpdate() {
	now := time.Now()
	p.earliest = now.Add(p.interval)
	p.heartbeatAt = maxTime(p.earliest, now.Add(p.heartbeatInterval))
}

func (p *telegramProgress) flush() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.timer = nil
	if p.closed {
		return
	}
	step, at := p.next()
	if at.IsZero() {
		return
	}
	if time.Until(at) > 0 {
		p.schedule()
		return
	}
	if err := p.write(step.label); err != nil {
		// A failed progress request may have reached Telegram. Avoid reposting
		// it or retrying an edit until the final answer is ready.
		p.closed = true
		return
	}
	p.shown = true
	if step.phase != "" {
		p.shownLabels[step.label] = true
	}
	p.recordUpdate()
	p.schedule()
}

func (p *telegramProgress) finish() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	if p.timer != nil {
		p.timer.Stop()
	}
}
