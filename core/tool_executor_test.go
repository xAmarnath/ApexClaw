package core

import (
	"apexclaw/model"
	"apexclaw/tools"
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testExecutor(defs ...*tools.ToolDef) *AgentSession {
	reg := NewToolRegistry()
	for _, d := range defs {
		reg.Register(d)
	}
	return &AgentSession{registry: reg, toolCache: NewToolCache(), toolAttempts: map[string]int{}, lastToolErr: map[string]string{}, lastToolArgs: map[string]string{}}
}
func call(id, name, args string) model.ToolCall {
	return model.ToolCall{ID: id, Name: name, ArgsJSON: args}
}

func TestBatchPreflightNoPartialActions(t *testing.T) {
	var ran atomic.Int32
	s := testExecutor(&tools.ToolDef{Name: "write", Execute: func(map[string]any) string { ran.Add(1); return "ok" }}, &tools.ToolDef{Name: "required", Args: []tools.ToolArg{{Name: "path", Type: tools.ArgString, Required: true}}})
	for _, bad := range []model.ToolCall{call("b", "unknown", "{}"), call("b", "required", "{}"), call("b", "write", "null")} {
		results := s.executeBatch(context.Background(), "test", []model.ToolCall{call("a", "write", "{}"), bad}, nil)
		if ran.Load() != 0 || results[0].Ok || results[1].Ok {
			t.Fatalf("partial batch ran: %v", results)
		}
	}
}

func TestBatchPreservesMutationOrderAndDuplicates(t *testing.T) {
	var state atomic.Int32
	s := testExecutor(&tools.ToolDef{Name: "write", Execute: func(map[string]any) string { return fmt.Sprint(state.Add(1)) }}, &tools.ToolDef{Name: "read_file", Execute: func(map[string]any) string { return fmt.Sprint(state.Load()) }})
	results := s.executeBatch(context.Background(), "test", []model.ToolCall{call("a", "write", "{}"), call("b", "read_file", "{}"), call("c", "write", "{}"), call("d", "read_file", "{}")}, nil)
	for i, want := range []string{"1", "1", "2", "2"} {
		if results[i].Output != want {
			t.Fatalf("result %d: %+v", i, results)
		}
	}
}

func TestBatchDependencyFailureAndCancellation(t *testing.T) {
	var ran atomic.Int32
	s := testExecutor(&tools.ToolDef{Name: "fail", Execute: func(map[string]any) string { return "Error: unavailable" }}, &tools.ToolDef{Name: "write", Execute: func(map[string]any) string { ran.Add(1); return "ok" }})
	b := call("b", "write", "{}")
	b.DependsOn = []string{"a"}
	results := s.executeBatch(context.Background(), "test", []model.ToolCall{call("a", "fail", "{}"), b}, nil)
	if results[1].Ok || ran.Load() != 0 || !strings.Contains(results[1].Error, "dependency") {
		t.Fatal(results)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	results = s.executeBatch(ctx, "test", []model.ToolCall{call("a", "write", "{}")}, nil)
	if results[0].Ok || ran.Load() != 0 {
		t.Fatal(results)
	}
}

func TestBatchBoundedParallelReads(t *testing.T) {
	var active, peak atomic.Int32
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	s := testExecutor(&tools.ToolDef{Name: "read_file", Execute: func(map[string]any) string {
		n := active.Add(1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		entered <- struct{}{}
		<-release
		active.Add(-1)
		return "ok"
	}})
	calls := []model.ToolCall{}
	for i := 0; i < 8; i++ {
		calls = append(calls, call(fmt.Sprint(i), "read_file", "{}"))
	}
	done := make(chan []model.ToolResult, 1)
	go func() { done <- s.executeBatch(context.Background(), "test", calls, nil) }()
	for i := 0; i < MaxParallelTools; i++ {
		select {
		case <-entered:
		case <-time.After(time.Second):
			close(release)
			t.Fatal("independent reads failed to run concurrently")
		}
	}
	close(release)
	select {
	case results := <-done:
		for _, r := range results {
			if !r.Ok {
				t.Fatal(r)
			}
		}
	case <-time.After(time.Second):
		t.Fatal("executor stuck")
	}
	if peak.Load() > MaxParallelTools {
		t.Fatal("parallel cap exceeded")
	}
}

type scriptedModel struct {
	replies []string
	calls   int
}

func (m *scriptedModel) AttachZAIFile(model.ZAIFile) {}
func (m *scriptedModel) Send(ctx context.Context, _ string, _ []model.Message) (model.Message, error) {
	if err := ctx.Err(); err != nil {
		return model.Message{}, err
	}
	if m.calls >= len(m.replies) {
		return model.Message{}, fmt.Errorf("unexpected model call")
	}
	reply := m.replies[m.calls]
	m.calls++
	return model.Message{Role: "assistant", Content: reply}, nil
}
func TestRunRecoversMalformedCallWithoutDeadlock(t *testing.T) {
	var ran atomic.Int32
	s := testExecutor(&tools.ToolDef{Name: "probe", Execute: func(map[string]any) string { ran.Add(1); return "ok" }})
	fake := &scriptedModel{replies: []string{"```tool_calls\n[{\"name\":\"probe\",\"args\":", "```tool_calls\n[{\"name\":\"probe\",\"args\":{}}]\n```", "Done."}}
	s.client = fake
	s.dynamicMaxIter = 5
	s.history = []model.Message{{Role: "system", Content: "test"}}
	done := make(chan error, 1)
	go func() {
		reply, err := s.Run(context.Background(), "test", "probe")
		if reply != "Done." && err == nil {
			err = fmt.Errorf("unexpected reply %q", reply)
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run deadlocked")
	}
	if ran.Load() != 1 || fake.calls != 3 {
		t.Fatalf("executed %d times, model calls %d", ran.Load(), fake.calls)
	}
}

func TestRunCanCompleteOnSixtiethIteration(t *testing.T) {
	if defaultMaxIterations != 60 {
		t.Fatalf("default iteration limit is %d, want 60", defaultMaxIterations)
	}
	previous := Cfg.MaxIterations
	Cfg.MaxIterations = defaultMaxIterations
	t.Cleanup(func() { Cfg.MaxIterations = previous })

	var executed int
	s := testExecutor(&tools.ToolDef{
		Name: "probe",
		Args: []tools.ToolArg{{Name: "step", Type: tools.ArgInt, Required: true}},
		Execute: func(map[string]any) string {
			executed++
			return "ok"
		},
	})
	fake := &scriptedModel{}
	for step := 1; step < 60; step++ {
		fake.replies = append(fake.replies, fmt.Sprintf("```tool_calls\n[{\"name\":\"probe\",\"args\":{\"step\":%d}}]\n```", step))
	}
	fake.replies = append(fake.replies, "Done.")
	s.client = fake
	s.history = []model.Message{{Role: "system", Content: "test"}}
	result, err := s.Run(context.Background(), "test", "Run the requested checks.")
	if err != nil || result != "Done." || executed != 59 || fake.calls != 60 {
		t.Fatalf("result %q, err %v, executed %d, model calls %d", result, err, executed, fake.calls)
	}
}

func TestRunDSMLRecoveryAndNoProtocolLeak(t *testing.T) {
	valid := `<｜｜DSML｜｜ calls><｜｜DSML｜｜ invoke name="probe"><｜｜DSML｜｜ parameter name="value" string="false">300</｜｜DSML｜｜ parameter></｜｜DSML｜｜ invoke></｜｜DSML｜｜ calls>`
	broken := strings.TrimSuffix(valid, "</｜｜DSML｜｜ calls>")
	for _, tc := range []struct {
		name     string
		replies  []string
		wantRuns int32
	}{
		{"valid", []string{valid, "Done."}, 1},
		{"recover", []string{broken, valid, "Done."}, 1},
		{"bounded_failure", []string{broken, broken, broken}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ran atomic.Int32
			s := testExecutor(&tools.ToolDef{Name: "probe", Args: []tools.ToolArg{{Name: "value", Type: tools.ArgInt, Required: true}}, Execute: func(args map[string]any) string {
				ran.Add(1)
				if fmt.Sprint(args["value"]) != "300" {
					t.Errorf("typed argument changed: %+v", args)
				}
				return "ok"
			}})
			fake := &scriptedModel{replies: tc.replies}
			s.client, s.dynamicMaxIter = fake, 6
			s.history = []model.Message{{Role: "system", Content: "test"}}
			var chunks strings.Builder
			reply, err := s.RunStream(context.Background(), "test", "probe", func(chunk string) { chunks.WriteString(chunk) })
			if err != nil || ran.Load() != tc.wantRuns || fake.calls != len(tc.replies) {
				t.Fatalf("err=%v ran=%d model=%d", err, ran.Load(), fake.calls)
			}
			if strings.Contains(chunks.String()+reply, "DSML") {
				t.Fatalf("protocol leaked: %s", chunks.String())
			}
			if tc.wantRuns > 0 && reply != "Done." {
				t.Fatal(reply)
			}
		})
	}
}

func TestRunClosesToolLoops(t *testing.T) {
	for _, tc := range []struct {
		name, tool string
		rounds     int
		varyArgs   bool
	}{
		{"successful repeated action", "probe", 4, false},
		{"research with changing queries", "web_search", 4, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var executed int
			s := testExecutor(&tools.ToolDef{
				Name: tc.tool,
				Args: []tools.ToolArg{{Name: "query", Type: tools.ArgString, Required: true}},
				Execute: func(map[string]any) string {
					executed++
					return "Same result."
				},
			})
			s.dynamicMaxIter = 60
			fake := &scriptedModel{}
			for round := range tc.rounds {
				query := "same"
				if tc.varyArgs {
					query = fmt.Sprint(round)
				}
				fake.replies = append(fake.replies, fmt.Sprintf("%s\n[{\u0022name\u0022:%q,\u0022args\u0022:{\u0022query\u0022:%q}}]\n%s", strings.Repeat("\x60", 3)+"tool_calls", tc.tool, query, strings.Repeat("\x60", 3)))
			}
			fake.replies = append(fake.replies, "Here is what I verified.")
			s.client = fake
			s.history = []model.Message{{Role: "system", Content: "test"}}
			var streamed string
			got, err := s.RunStream(context.Background(), "test", "Answer my question.", func(chunk string) { streamed = chunk })
			if streamed != got {
				t.Fatalf("last streamed chunk %q, want final answer %q", streamed, got)
			}
			if err != nil || got != "Here is what I verified." || executed != tc.rounds || fake.calls != tc.rounds+1 {
				t.Fatalf("result %q, err %v, executions %d, model calls %d", got, err, executed, fake.calls)
			}
		})
	}
}
