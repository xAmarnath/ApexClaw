package core

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/xAmarnath/gogram/telegram"
)

func TestTelegramProgressOnlyShowsSustainedMilestones(t *testing.T) {
	stages := make(chan string, 8)
	const interval = 150 * time.Millisecond
	p := newTelegramProgress(20*time.Millisecond, interval, func(stage string) error { stages <- stage; return nil })
	t.Cleanup(p.finish)
	get := func(want string) {
		t.Helper()
		select {
		case got := <-stages:
			if got != want {
				t.Fatalf("status %q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no status %q", want)
		}
	}
	p.acknowledge()
	acknowledged := time.Now()
	p.observe("__TOOL_CALL:a\x1fInstalling ripgrep.__\n")
	get("Installing ripgrep.")
	if time.Since(acknowledged) < interval-10*time.Millisecond {
		t.Fatal("progress edit ignored the acknowledgement throttle")
	}
	first := time.Now()
	p.observe("__TOOL_RESULT:a\x1fInstalling ripgrep.\x1fok__\n")
	p.observe("__TOOL_CALL:b\x1fInstalling jq.__\n")
	p.observe("__TOOL_RESULT:b\x1fInstalling jq.\x1fok__\n")
	p.observe("__TOOL_CALL:c\x1fRunning the Go tests.__\n")
	p.observe("__TOOL_RESULT:c\x1fRunning the Go tests.\x1fok__\n")
	p.observe("__TOOL_CALL:d\x1fChecking the available files and their details.__\n")
	p.observe("__TOOL_CALL:e\x1fCompiling the Go application.__\n")
	get("Compiling the Go application.")
	if time.Since(first) < interval-10*time.Millisecond {
		t.Fatal("milestone edit ignored throttle")
	}
	p.observe("__TOOL_RESULT:e\x1fCompiling the Go application.\x1fok__\n")
	p.observe("__TOOL_CALL:f\x1fRunning the Go tests.__\n")
	get("Running the Go tests.")
	p.observe("__TOOL_RESULT:f\x1fRunning the Go tests.\x1fok__\n")
	p.observe("__TOOL_CALL:g\x1fStarting the updated containers.__\n")
	p.finish()
	p.flush() // A callback waking after finalization must do nothing.
	select {
	case got := <-stages:
		t.Fatalf("unexpected status after finalization: %q", got)
	default:
	}
}

func TestTelegramShowsDistinctTargetsInSamePhase(t *testing.T) {
	got := make(chan string, 4)
	p := newTelegramProgress(0, 0, func(text string) error { got <- text; return nil })
	t.Cleanup(p.finish)
	for _, label := range []string{"Installing ripgrep.", "Installing jq."} {
		p.observe("__TOOL_CALL:c1\x1f" + label + "__\n")
		select {
		case text := <-got:
			if text != label {
				t.Fatalf("status %q, want %q", text, label)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing status %q", label)
		}
		p.observe("__TOOL_RESULT:c1\x1f" + label + "\x1fok__\n")
	}
	p.observe("__TOOL_CALL:c1\x1fInstalling ripgrep.__\n")
	select {
	case text := <-got:
		t.Fatalf("duplicated a previous milestone: %q", text)
	default:
	}
}

func TestTelegramHeartbeatTracksActiveWork(t *testing.T) {
	stages := make(chan string, 8)
	p := newTelegramProgress(0, 0, func(text string) error { stages <- text; return nil })
	p.heartbeatInterval = 70 * time.Millisecond
	p.acknowledge()
	t.Cleanup(p.finish)

	expect := func(prefix string) {
		t.Helper()
		select {
		case got := <-stages:
			if !strings.HasPrefix(got, prefix) {
				t.Fatalf("status %q, want prefix %q", got, prefix)
			}
		case <-time.After(time.Second):
			t.Fatalf("missing status %q", prefix)
		}
	}
	p.observe("__TOOL_CALL:c1\x1fInstalling ripgrep.__\n")
	expect("Installing ripgrep.")
	expect("Installing ripgrep. Elapsed:")
	p.observe("__TOOL_RESULT:c1\x1fInstalling ripgrep.\x1fok__\n")
	expect("Still working on your request. Elapsed:")
	p.finish()
	select {
	case got := <-stages:
		t.Fatalf("unexpected update after finish: %q", got)
	case <-time.After(2 * p.heartbeatInterval):
	}
}

func TestTelegramFinalEditsProgressAndSendsOnlyTheRemainingParts(t *testing.T) {
	opts := &telegram.SendOptions{ReplyID: 3, RandomID: 112}
	var actions []string
	edit := func(id int32, text string, part *telegram.SendOptions) error {
		if id != 5 || part.RandomID != 112 {
			t.Fatal("invalid first part", id, part)
		}
		actions = append(actions, "edit:"+text)
		return nil
	}
	send := func(text string, part *telegram.SendOptions) error {
		if part.ReplyID != 3 || part.RandomID == 112 {
			t.Fatal("invalid continuation", part)
		}
		actions = append(actions, "send:"+text)
		return nil
	}
	if err := deliverTelegramReply([]string{"first", "second"}, 5, opts, edit, send); err != nil {
		t.Fatal(err)
	}
	if want := []string{"edit:first", "send:second"}; !reflect.DeepEqual(actions, want) {
		t.Fatal(actions)
	}
}
