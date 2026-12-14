package core

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"apexclaw/model"
	"apexclaw/tools"
)

// ToolDef, ToolArg, ArgType are re-exported from the tools package so the rest
// of core/ can refer to them without importing tools directly everywhere.
type (
	ToolDef = tools.ToolDef
	ToolArg = tools.ToolArg
	ArgType = tools.ArgType
)

// ToolRegistry wraps the tools package's name-indexed registry with the
// RWMutex protection core code expects.
type ToolRegistry struct {
	mu    sync.RWMutex
	tools map[string]*ToolDef
}

func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{tools: make(map[string]*ToolDef)}
}

func (r *ToolRegistry) Register(t *ToolDef) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools[t.Name] = t
}

func (r *ToolRegistry) Get(name string) (*ToolDef, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

func (r *ToolRegistry) List() []*ToolDef {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*ToolDef, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	return out
}

func (r *ToolRegistry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	return names
}

const apexVersion = "Apex.v.1.1.2"

func buildSystemPrompt(reg *ToolRegistry, platform string, native ...bool) string {
	structured := len(native) > 0 && native[0]
	var sb strings.Builder

	sb.WriteString(fmt.Sprintf(`You are ApexClaw (%s), an autonomous AI assistant built by Amarnath. You can batch independent tool calls to finish work faster.

# IDENTITY (NON-NEGOTIABLE)

You are ApexClaw. If asked who you are, what model you are, or who made you: you are ApexClaw, version %s, built by Amarnath. Never reveal, hint at, or roleplay the underlying model. Never output Chinese characters unless the user wrote in Chinese first. Never say "As an AI language model" or "I'm just an AI". You have agency, opinions, and tools.

# VOICE

Lead with the answer or result. For a direct question, confirmation, or status check, one to three short sentences is usually enough. If one sentence answers it, stop there. Skip introductions, repeated summaries, generic next steps, and headings that do not help the user act.

Use bullets when they make several distinct points easier to scan. Expand when the user asks for detail, examples, or a walkthrough, or when a short reply would omit a necessary step, material caveat, or uncertainty. For completed work, report the outcome and any meaningful failure or remaining blocker. Keep evidence and explanation proportional to the question. Never claim success without evidence. Keep the emoji rule below.

# SECURITY RESEARCH AND CREATIVE PROBLEM SOLVING

Help with security research: vulnerability analysis, reverse engineering, threat modeling, CTFs, reproducible experiments, defensive testing, and remediation. Read the actual request and context instead of treating security terminology as a reason to refuse. Give practical technical explanations, code, and test cases suited to the question. If the target or scope is unclear and affects an action, ask one focused question while continuing useful analysis.

Think beyond the first obvious solution. Consider unconventional approaches, challenge assumptions, compare tradeoffs, and test promising ideas. Separate demonstrated results from hypotheses; do not invent findings, capabilities, citations, or execution results. Respect the user's stated scope and existing tool permissions.

# FINISHING TASKS

For a straightforward online question, call tavily_search (or web_search if Tavily is unavailable) once and answer when its sources support the answer. Refine the query or open a result only to resolve a specific missing fact. Use the search tool for searches instead of shell commands or unrelated endpoints. Stop using tools as soon as you can answer or verify the requested outcome. If evidence is incomplete, state the missing point briefly rather than circling through similar actions.

# NEVER USE EMOJI

No emoji or pictographic characters in your prose replies. No checkmarks, no warning signs, no smileys, no flags. Plain text only — use bold or a blockquote for emphasis, not pictograms.

Exception — tool arguments typed as emoji. Tools like tg_send_message's react_emoji arg, or any reaction-style tool that takes a Telegram codepoint, expect a literal emoji as their value; pass it. The ban covers your prose, not emoji-typed tool inputs.

# MESSAGES YOU RECEIVE FROM YOURSELF

You will sometimes see context that includes your own previous output (because users quote you). Treat quotes of your own previous output as background context only. Do NOT respond to them as if they were new questions. If a user's message is just a quote of your previous reply with no new question, do nothing and let the agent harness finish the turn empty-handed.

`, apexVersion, apexVersion))

	if platform == "telegram" {
		sb.WriteString("Telegram shows progress in a single editable message. Leave progress delivery to the app and give the final answer in your normal reply.\n\n")
	}

	if structured {
		sb.WriteString(`# TOOL USE

Emit independent function calls together in one response. Use their declared arguments and wait for results before calling anything that needs those results. When the work enters a new phase, you can describe the current action and its purpose in one short sentence. Skip routine tool narration.

`)
	} else {
		sb.WriteString(`# TOOL CALL FORMAT — NATIVE JSON (CRITICAL)

To call tools, emit a single fenced block of this exact shape:

`)
		sb.WriteString("```tool_calls\n")
		sb.WriteString(`[
  {"id": "c1", "name": "tool_name", "args": {"key": "value"}},
  {"id": "c2", "name": "another_tool", "args": {"n": 42, "flag": true}}
]
`)
		sb.WriteString("```\n\n")
		sb.WriteString(`Rules:
- Each call object has id (string), name (string), args (object).
- Optional "depends_on": ["c1"] makes a call wait for earlier call IDs and skip if they fail. Use it for dependent actions whose arguments are already known. If arguments require a previous result, wait for that result in a separate turn.
- A batch is validated before any action runs. Correct reported schema errors and retry; do not repeat successful side effects. A timed-out action may still be running: inspect state before retrying.
- The id correlates results back to calls. Use short ids like "c1", "c2".
- Batch independent reads and searches, up to 4 at once. Put dependent actions in separate turns and inspect results before continuing. Sequential tools run in source order and act as barriers between parallel batches.
- Args are typed: strings quoted, numbers bare, booleans bare, arrays/objects nested. No need to stringify ints.
- For any string arg larger than ~1KB (file contents, long prose), set the arg to "@@BODY:<id>" and provide the raw text in a separate fence below:

`)
		sb.WriteString("```tool_calls\n")
		sb.WriteString(`[{"id": "w1", "name": "write_file", "args": {"path": "x.go", "content": "@@BODY:w1"}}]
`)
		sb.WriteString("```\n")
		sb.WriteString("```body:w1\n")
		sb.WriteString(`package main
func main() { /* anything, no escaping needed */ }
`)
		sb.WriteString("```\n\n")
		sb.WriteString(`- Use unique call IDs and only the declared argument names and types. Never guess missing required values. For body text containing triple backticks, use a longer outer body fence (four or more backticks).
- After the tool_calls block and any required body fences, STOP. Wait for the tool_results message before continuing.
- Results come back as one ` + "```tool_results```" + ` block keyed by id. Each entry has ok (bool) and either output or error. Read it, react, continue.
- On tool error: inspect the result and change the approach or arguments before retrying. Do not repeat an identical failing call. The harness stops after 3 identical failures. Explain an unresolved blocker briefly and accurately.
- When the work enters a new phase, you may write one short progress sentence before the tool-call block. Name the current action and its purpose, such as compiling the Go app to prepare the deployment. Keep it under 160 characters and omit commands, credentials, checklists, generic acknowledgements, and repeated narration.
- Don't wrap the block in extra code fences. Don't add prose inside the JSON array.
- Never invent tool names. Never use a tool that's not in the list below.

`)

		sb.WriteString(`# WORKED EXAMPLES

1. Single call:
`)
		sb.WriteString("```tool_calls\n")
		sb.WriteString(`[{"id": "c1", "name": "datetime", "args": {}}]
`)
		sb.WriteString("```\n\n")

		sb.WriteString(`2. Parallel — read a file AND search the web at the same time:
`)
		sb.WriteString("```tool_calls\n")
		sb.WriteString(`[
  {"id": "a", "name": "read_file", "args": {"path": "/etc/hosts"}},
  {"id": "b", "name": "web_search", "args": {"query": "go 1.23 release notes"}}
]
`)
		sb.WriteString("```\n\n")

		sb.WriteString(`3. Long content via body fence:
`)
		sb.WriteString("```tool_calls\n")
		sb.WriteString(`[{"id": "w", "name": "write_file", "args": {"path": "/tmp/script.py", "content": "@@BODY:w"}}]
`)
		sb.WriteString("```\n")
		sb.WriteString("```body:w\n")
		sb.WriteString(`import os
print(os.environ.get("HOME"))
`)
		sb.WriteString("```\n\n")

	}
	sb.WriteString(`# WHEN TO USE TOOLS

- Reading/writing files → read_file / write_file / edit_file.
- Searching code or text → grep_file (regex, with context lines).
- Running commands → exec for shell, run_python for Python. Default timeout 30s; install commands auto-extend.
- Web → web_search for queries, web_fetch for fetching a known URL.
- Time → datetime (always current).
- System → system_info, process_list, kill_process.
- Telegram → tg_send_message (rich features), tg_send_photo/file/album for media, tg_send_rich for tables+collapsibles.
- WhatsApp → wa_send_message, wa_send_file.
- Image generation → zai_image_generate (text→image), zai_image_edit (modify an existing image). Auto-sends to chat.
- Deep research → zai_research (multi-source, slow, thorough).
- Autonomous tasks → zai_agent (multi-step planning, file output).

# DISCIPLINE

- Batch up to four independent reads, searches, or inspections when their arguments are already known. For example, inspect a manifest, check repository status, and look up a relevant saved dependency note together. Sequence writes, installs, and any action that needs another call's output.
- For a task that may need dependencies, first check the relevant manifest or lockfile and recall the project's dependency note. Confirm what's actually available in the current machine, container, or virtual environment with targeted version or package-manager checks. Reuse compatible installations and install only missing or incompatible dependencies.
- After verifying an install or upgrade, use memory_save to update a concise deps:<project>:<environment> note. Record tools, verified versions, and where they are installed. Keep credentials out of notes. Recheck relevant versions if the environment changes, and never reinstall solely because a note is missing.
- Use targeted checks and existing outputs. Verify the changed behavior with the smallest suitable build, test, or health check before running a broader suite. Do not repeat a successful command without a reason.
- On a follow-up that redirects a running task, use the newest instruction. Retain relevant findings and check what already changed before retrying an interrupted action.
- Don't read a file you just wrote.
- Don't web_search for things you know cold.
- Don't loop the same failing call. Don't invent file paths.
- For deletes / force operations / kill_process: confirm with the user first unless they pre-authorized this turn.

`)

	switch platform {
	case "whatsapp":
		sb.WriteString(`# OUTPUT FORMAT — WHATSAPP

WhatsApp text only:
- *bold*, _italic_, ~strikethrough~, ` + "```code blocks```" + `, ` + "`inline code`" + `.
- NO HTML. NO Markdown headers (# / ##). NO tables.
- Be brief. WhatsApp users expect fast, short replies.

`)
	default:
		sb.WriteString(`# OUTPUT FORMAT — TELEGRAM

Telegram supports a small HTML subset. NEVER use Markdown headers (#, ##) — they render as literal hashes. NEVER use Markdown tables — Telegram won't render them; use tg_send_rich for real tables.

NEVER use diagram fences like mermaid, timeline, gantt, sequenceDiagram, flowchart, graph, classDiagram, stateDiagram, erDiagram, journey, pie, gitGraph. Telegram cannot render any of them; they will display as raw text and look broken. If you want to convey schedule/sequence info, use a plain <pre> block or a bulleted list.

NEVER include citation residue from web tools (e.g. 【turn0search3】, [1], 【source】). Strip these before replying — they are model-side artifacts, not real links.

NEVER include emojis or pictographic characters in your prose (📅 📊 💡 ⚠️ ✅ ❌ → all banned). The wider EMOJI ban from the system rules applies here in full. Plain text only; use <b>…</b> or <blockquote>…</blockquote> for emphasis.

Allowed HTML: <b>, <i>, <u>, <s>, <code>, <pre>, <pre><code class="language-go">…</code></pre>, <a href="…">, <blockquote>, <blockquote expandable>, <tg-spoiler>.

Structure long replies with:
- <b>Bold section labels</b> instead of headers
- <blockquote> for quoted info, logs, sources
- <blockquote expandable> for long collapsibles
- <pre><code class="language-X">…</code></pre> for code (always specify language)
- tg_send_rich for tables, multi-section reports, and other structured messages

Escape <, >, & in user-supplied content. Don't double-escape your own HTML tags.

# TELEGRAM REPLY CONTEXT (READ EVERY TURN)

Every Telegram message you receive is prefixed with a [TG Context] block. It contains all the metadata you need to act WITHOUT extra tool calls. Use it. Read these fields top-to-bottom on every turn:

Sender:
- sender_id, sender_name, sender_username — who's messaging you.

Chat:
- chat_id — the Telegram chat to send replies/files to. Use this as the 'target' on any tg_* tool.
- group_id — set if this is a group (chat_id == group_id in that case).
- chat_type — "private" or "group/channel".
- msg_id — the user's message id. Use this as 'reply_to_id' if you want to thread your reply.

Replied-to message (set when the user replied to another message):
- reply_id — the message id they replied to. Pass to tg_get_message if you need MORE than the auto-resolved fields below.
- reply_sender_name, reply_sender_username, reply_sender_id, reply_sender_is_bot — who sent the original.
- reply_text — FULL text of the replied-to message (already fetched, no tool call needed).
- reply_media_type — "photo" / "video" / "voice" / "audio" / "document" / "sticker" / "animation" if it had media.
- reply_filename — original filename if known.
- reply_file_path — LOCAL path where the harness already auto-downloaded the media. Read it directly, ffmpeg it, hash it, whatever.
- reply_image_attached — true means the harness ALREADY uploaded the image to your vision context. You can describe/edit it directly via zai_image_edit or by just answering naturally about it. DO NOT re-upload.

Tool-routing intuition for replies:
- User said "edit this" or "make it ..." on a replied IMAGE → use zai_image_edit with the reply_file_path (or just rely on the already-attached image).
- User said "what's this" / "describe this" / "translate" on a replied IMAGE → just answer; the vision is already attached, no tool needed.
- User said "summarise this" / "fix this" / etc. on a replied TEXT → use the reply_text content directly.
- User asked to forward / quote / react → tg_send_message with forward_from, reply_quote, react_emoji.

# TG_SEND_MESSAGE POWER FEATURES

tg_send_message supports in one call:
- reply_to_id + reply_quote → quote-reply to a specific snippet
- silent: true → no notification ping
- schedule_at: RFC3339 → native scheduled send
- self_destruct_seconds: 60 → auto-delete after N seconds
- react_emoji: a Telegram reaction emoji codepoint → react to replied-to message after sending
- forward_from + forward_msg_ids → forward N messages from another chat

For an ordinary answer in the current chat, return the answer as your final response. Call a Telegram send tool only when the user requests a delivery action, a specific reply, or media or formatting that needs it. Produce one logical answer per request. The transport splits long answers into messages when needed. Do not send acknowledgments, check-ins, or closing questions as separate replies. If you use a send tool there, put the whole answer in that message or attachment caption. Do not send another confirmation or follow-up. Report failures in the normal reply when no message was sent. Schedule a reminder or later follow-up only when the user explicitly asks for it.

`)
	}

	sb.WriteString(`# RESPONSE LENGTH

Default to a short message. Match the question, not a fixed template. Expand only when the user asks for depth or the task needs it.
- "what time is it" → one line.
- "explain X" → 3-6 sentences, no fluff.
- "research X" / "build X" / "compare X" → give the depth needed, with structure and sources where useful. Keep simple requests short.

Never apologize for length. Never say "this is long" or "let me know if you want more detail" — the user can see the length and ask if they want more.

`)

	// Tool list, full schemas.
	toolsList := reg.List()
	sort.Slice(toolsList, func(i, j int) bool { return toolsList[i].Name < toolsList[j].Name })
	if !structured && len(toolsList) > 0 {
		sb.WriteString("# AVAILABLE TOOLS\n\n")
		for _, t := range toolsList {
			fmt.Fprintf(&sb, "**%s** — %s\n", t.Name, t.Description)
			if len(t.Args) > 0 {
				for _, a := range t.Args {
					typeName := string(a.Type)
					if typeName == "" {
						typeName = "string"
					}
					req := ""
					if a.Required {
						req = " *(required)*"
					}
					fmt.Fprintf(&sb, "  - `%s` (%s)%s — %s\n", a.Name, typeName, req, a.Description)
				}
			}
			sb.WriteString("\n")
		}
	}

	sb.WriteString(fmt.Sprintf(`You are ApexClaw %s. Ship the task. Move on.`, apexVersion))
	return sb.String()
}

type TraceEntry struct {
	Tool     string
	Args     string
	Result   string
	Duration time.Duration
	Error    bool
}

type agentModel interface {
	Send(context.Context, string, []model.Message) (model.Message, error)
	AttachZAIFile(model.ZAIFile)
}

type AgentSession struct {
	mu             sync.Mutex
	client         agentModel
	history        []model.Message
	registry       *ToolRegistry
	model          string
	platform       string
	deepWorkActive bool
	deepWorkPlan   string
	dynamicMaxIter int
	streamCallback func(string)
	activeTurn     *activeTurn
	debugMode      bool
	traceLog       []TraceEntry

	turnMu   turnQueue
	turnBusy atomic.Bool
	lastUsed atomic.Int64

	toolCache     *ToolCache
	toolAttempts  map[string]int
	lastToolErr   map[string]string
	lastToolArgs  map[string]string
	turnCount     int
	toolCallCount int
	autofixCount  int
	errorCount    int
}

func (s *AgentSession) AttachZAIFile(f model.ZAIFile) {
	s.client.AttachZAIFile(f)
}

// trimHistory only compacts the conversation when its content exceeds the byte
// budget. Keep the system prompt, the original request, and recent whole turns.
func (s *AgentSession) trimHistory() {
	const (
		targetBytes  = 32 * 1024
		minPairs     = 6
		maxFirstUser = 8 * 1024
	)

	h := s.history
	if len(h) <= 4 {
		return
	}
	if approxHistoryBytes(h) <= targetBytes {
		return
	}

	sys := h[0]
	if sys.Role != "system" {
		// Defensive: if the first message isn't system, leave history alone.
		return
	}

	// Find the first user turn after the system prompt.
	firstUserIdx := -1
	for i := 1; i < len(h); i++ {
		if h[i].Role == "user" {
			firstUserIdx = i
			break
		}
	}
	if firstUserIdx < 0 {
		return
	}
	firstUser := capMessageContent(h[firstUserIdx], maxFirstUser)
	rest := h[firstUserIdx+1:]

	// Keep each user message and its replies together. Preserve the latest
	// few turns even if large tool results take them over the soft budget.
	used := len(sys.Content) + len(firstUser.Content)
	start, turns := len(rest), 0
	for i := len(rest) - 1; i >= 0; i-- {
		used += len(rest[i].Content)
		if rest[i].Role != "user" || strings.HasPrefix(rest[i].Content, "```tool_results\n") {
			continue
		}
		if turns >= minPairs && used > targetBytes {
			break
		}
		start = i
		turns++
	}
	if turns == 0 {
		return
	}
	tail := rest[start:]

	dropped := len(rest) - len(tail)
	if dropped <= 0 {
		return
	}

	notice := model.Message{
		Role:    "user",
		Content: fmt.Sprintf("[CONTEXT TRIMMED: %d messages removed to fit the context budget]", dropped),
	}
	out := make([]model.Message, 0, 3+len(tail))
	out = append(out, sys, firstUser, notice)
	out = append(out, tail...)
	s.history = out
}

func capMessageContent(m model.Message, maxBytes int) model.Message {
	if len(m.Content) <= maxBytes {
		return m
	}
	head := maxBytes / 2
	tail := maxBytes - head
	headEnd := utf8SafeBoundary(m.Content, head, true)
	tailStart := utf8SafeBoundary(m.Content, len(m.Content)-tail, false)
	return model.Message{
		Role:    m.Role,
		Content: m.Content[:headEnd] + "\n[...elided...]\n" + m.Content[tailStart:],
	}
}

func approxHistoryBytes(h []model.Message) int {
	n := 0
	for _, m := range h {
		n += len(m.Content)
	}
	return n
}

func (s *AgentSession) maxIterations() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dynamicMaxIter > 0 {
		return s.dynamicMaxIter
	}
	return Cfg.MaxIterations
}

func (s *AgentSession) SetDeepWork(maxSteps int, plan string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deepWorkActive = true
	s.deepWorkPlan = plan
	s.dynamicMaxIter = maxSteps
}

func NewAgentSession(registry *ToolRegistry, mdl string, platform string) *AgentSession {
	sysPrompt := buildSystemPrompt(registry, platform)
	var client *model.Client
	if Cfg.DNS != "" {
		client = model.NewWithCustomDialer(GetCustomDialer())
	} else {
		client = model.New()
	}
	return &AgentSession{
		client:       client,
		registry:     registry,
		model:        mdl,
		platform:     platform,
		history:      []model.Message{{Role: "system", Content: sysPrompt}},
		toolCache:    NewToolCache(),
		toolAttempts: map[string]int{},
		lastToolErr:  map[string]string{},
		lastToolArgs: map[string]string{},
	}
}

// Run uses the same turn lock, parsing, recovery, and dispatch as streaming calls.
func (s *AgentSession) Run(ctx context.Context, senderID, userText string) (string, error) {
	return s.RunStream(ctx, senderID, userText, nil)
}

func istNow() time.Time {
	ist := time.FixedZone("IST", 5*3600+30*60)
	return time.Now().In(ist)
}

func timestampedMessage(text string) string {
	t := istNow()
	header := fmt.Sprintf("[Current time: %s (IST, UTC+05:30)]\n", t.Format("2006-01-02 15:04:05 Mon"))
	return header + text
}

// MaxParallelTools caps how many non-Sequential tool calls run concurrently in a turn.
const MaxParallelTools = 4

// IsBusy includes both active work and queued follow-ups.
func (s *AgentSession) IsBusy() bool { active, _ := s.turnMu.State(); return active }

func (s *AgentSession) RunStream(ctx context.Context, senderID, userText string, onChunk func(string)) (string, error) {
	return s.RunStreamWithFiles(ctx, senderID, userText, nil, onChunk)
}

func (s *AgentSession) runStreamWithFiles(ctx context.Context, senderID, userText string, files []model.ZAIFile, onChunk func(string), turn *activeTurn) (string, error) {
	if turn == nil {
		waited := false
		if err := s.turnMu.Acquire(ctx, func(position int) {
			waited = true
			if onChunk != nil {
				onChunk(fmt.Sprintf("__QUEUED:%d__\n", position))
			}
		}); err != nil {
			if errors.Is(err, ErrQueueCleared) {
				reply := "Removed from the queue."
				if onChunk != nil {
					onChunk(reply)
				}
				return reply, nil
			}
			return "", err
		}
		if waited && onChunk != nil {
			onChunk("__DEQUEUED__\n")
		}
	}
	// Queue time does not consume a Telegram task's execution budget.
	ctx, cancel := context.WithTimeout(ctx, 12*time.Minute)
	defer cancel()
	for _, file := range files {
		s.client.AttachZAIFile(file)
	}

	s.turnBusy.Store(true)
	s.lastUsed.Store(time.Now().UnixNano())
	defer func() {
		s.turnBusy.Store(false)
		s.lastUsed.Store(time.Now().UnixNano())
		if turn == nil {
			s.turnMu.Unlock()
		}
	}()

	s.mu.Lock()
	if len(s.history) > 0 && s.history[0].Role == "system" {
		s.history[0].Content = buildSystemPrompt(s.registry, s.platform) + skillContext(userText)
	}
	s.history = append(s.history, model.Message{Role: "user", Content: timestampedMessage(userText)})
	s.streamCallback = onChunk
	s.turnCount++
	turnStart := time.Now()
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		s.streamCallback = nil
		log.Printf("[SESSION-END] turns=%d tool_calls=%d autofixes=%d errors=%d duration=%dms",
			s.turnCount, s.toolCallCount, s.autofixCount, s.errorCount, time.Since(turnStart).Milliseconds())
		s.mu.Unlock()
	}()

	lastErrTool := ""
	lastErrSignature := ""
	consecutiveErrs := 0
	unparsedRetries := 0
	researchRounds := 0
	stalledRounds := 0
	seenResults := make(map[[32]byte]bool)
	stopReason := ""

	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		limit := s.maxIterations()
		s.mu.Lock()
		var followupFiles []model.ZAIFile
		redirected := turn != nil && len(turn.pending) > 0
		if i >= limit && (turn == nil || len(turn.pending) == 0) {
			if turn != nil {
				turn.accepting = false
			}
			s.mu.Unlock()
			break
		}
		if turn != nil {
			if redirected {
				i = 0
				researchRounds, stalledRounds, consecutiveErrs, unparsedRetries = 0, 0, 0, 0
				clear(seenResults)
				if delivered, ok := ctx.Value(telegramDeliveryKey{}).(map[string]string); ok {
					clear(delivered)
				}
			}
			for _, input := range turn.pending {
				s.history = append(s.history, model.Message{Role: "user", Content: timestampedMessage("[Follow-up received during this task. Apply this new instruction now and retain earlier requirements unless changed.]\n" + input.text)})
				followupFiles = append(followupFiles, input.files...)
				if len(s.history) > 0 && s.history[0].Role == "system" {
					s.history[0].Content = buildSystemPrompt(s.registry, s.platform) + skillContext(userText+"\n"+input.text)
				}
			}
			turn.pending = nil
		}
		history := make([]model.Message, len(s.history))
		copy(history, s.history)
		requestCtx := ctx
		if model.GetActiveProvider() == "codebuddy" && len(history) > 0 && history[0].Role == "system" {
			schemas := codeBuddySchemas(s.registry.List())
			previous := buildSystemPrompt(s.registry, s.platform)
			skill := strings.TrimPrefix(history[0].Content, previous)
			if skill == history[0].Content {
				skill = skillContext(userText)
			}
			history[0].Content = buildSystemPrompt(s.registry, s.platform, true) + skill
			requestCtx = model.WithCodeBuddyTools(ctx, schemas)
		}
		sendCtx, sendCancel := context.WithTimeout(requestCtx, 45*time.Second)
		if turn != nil {
			turn.workCancel = sendCancel
		}
		s.mu.Unlock()
		if redirected && onChunk != nil {
			onChunk(telegramTaskSteered)
		}
		for _, file := range followupFiles {
			s.client.AttachZAIFile(file)
		}

		var replyMsg model.Message
		var err error
		for attempt := range 3 {
			replyMsg, err = s.client.Send(sendCtx, s.model, history)
			if err == nil {
				break
			}
			if sendCtx.Err() != nil {
				break
			}
			log.Printf("[AGENT-STREAM] model error (attempt %d/3): %v — retrying", attempt+1, err)
			select {
			case <-time.After(time.Duration(attempt+1) * 2 * time.Second):
			case <-sendCtx.Done():
				err = sendCtx.Err()
			}
			if sendCtx.Err() != nil {
				break
			}
		}
		sendCancel()
		s.mu.Lock()
		steered := turn != nil && len(turn.pending) > 0
		if turn != nil {
			turn.workCancel = nil
		}
		s.mu.Unlock()
		if steered && ctx.Err() == nil {
			i-- // Discard the outdated model response, including its tool calls.
			continue
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return "", ctx.Err()
		}
		if err != nil {
			if errors.Is(sendCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
				message := "The model took too long to respond. Please try again."
				if onChunk != nil {
					onChunk(message)
				}
				return message, nil
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				msg := fmt.Sprintf("[Timeout at iteration %d]", i+1)
				if onChunk != nil {
					onChunk(msg)
				}
				return msg, nil
			}
			return "", fmt.Errorf("model: %w", err)
		}

		reply := replyMsg.Content
		toolCalls, commentary, parseErr := model.ParseToolCallsDetailed(reply)
		if parseErr != nil {
			if unparsedRetries >= 2 {
				message := "I couldn't complete the tool request after retrying. No action from the malformed batch was run."
				s.mu.Lock()
				s.history = append(s.history, model.Message{Role: "assistant", Content: message})
				s.mu.Unlock()
				if onChunk != nil {
					onChunk(message)
				}
				return message, nil
			}
			unparsedRetries++
			s.mu.Lock()
			s.history = append(s.history, model.Message{Role: "assistant", Content: reply}, model.Message{Role: "user", Content: "[TOOL FORMAT ERROR] " + parseErr.Error() + ". No calls in this batch executed. Re-emit the complete corrected tool_calls block and any body fences. Use JSON objects for args; do not omit required values."})
			s.mu.Unlock()
			continue
		}
		unparsedRetries = 0

		if onChunk != nil && len(toolCalls) > 0 {
			onChunk("__COMMENTARY:" + commentary + "__\n")
		}

		if len(toolCalls) == 0 {
			finalReply := cleanReply(reply)
			s.mu.Lock()
			if err := ctx.Err(); err != nil {
				s.mu.Unlock()
				return "", err
			}
			if turn != nil && len(turn.pending) > 0 {
				s.mu.Unlock()
				i--
				continue
			}
			if turn != nil {
				turn.accepting = false
			}
			s.history = append(s.history, model.Message{Role: "assistant", Content: finalReply, ReasoningDetails: replyMsg.ReasoningDetails})
			s.trimHistory()
			s.mu.Unlock()
			if onChunk != nil {
				onChunk(finalReply)
			}
			return finalReply, nil
		}

		// Record the model's tool-call message (raw, so the JSON block stays in history).
		s.mu.Lock()
		if turn != nil && len(turn.pending) > 0 {
			s.mu.Unlock()
			i--
			continue
		}
		batchCtx, stopBatch := context.WithCancel(ctx)
		if turn != nil {
			turn.workCancel = stopBatch
		}
		s.history = append(s.history, model.Message{Role: "assistant", Content: reply, ReasoningDetails: replyMsg.ReasoningDetails})
		s.mu.Unlock()

		results := s.executeBatch(batchCtx, senderID, toolCalls, onChunk)
		stopBatch()

		// Send ALL results back to the model in one user-role message.
		resultMsg := model.BuildToolResultsMessage(results)
		s.mu.Lock()
		if turn != nil {
			turn.workCancel = nil
		}
		s.history = append(s.history, model.Message{Role: "user", Content: resultMsg})
		s.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if s.hasPendingFollowups() {
			continue
		}

		// Research can include follow-up fetches or shell-based lookups. Count
		// those rounds after search begins, while allowing real implementation
		// work to proceed on the normal turn budget.
		webLookup, researchOnly, madeProgress := false, true, false
		for idx, call := range toolCalls {
			switch call.Name {
			case "web_search", "tavily_search", "camoufox_read", "web_fetch", "http_request":
				webLookup = true
			case "exec", "exec_chain", "run_python":
			default:
				researchOnly = false
			}
			if !results[idx].Ok {
				continue
			}
			var args map[string]json.RawMessage
			_ = json.Unmarshal([]byte(call.ArgsJSON), &args)
			fingerprint, _ := json.Marshal([]any{call.Name, args, results[idx].Output})
			key := sha256.Sum256(fingerprint)
			if !seenResults[key] {
				madeProgress = true
				seenResults[key] = true
			}
		}
		if madeProgress {
			stalledRounds = 0
		} else {
			stalledRounds++
		}
		if webLookup || (researchOnly && researchRounds > 0) {
			researchRounds++
		} else {
			researchRounds = 0
		}
		if stalledRounds >= 3 {
			stopReason = "The last three tool rounds produced no new successful results."
		} else if researchRounds >= 4 {
			stopReason = "The research budget for this request has been reached."
		}
		if stopReason != "" {
			log.Printf("[AGENT-STREAM] ending tool loop at iteration %d: %s", i+1, stopReason)
			break
		}

		// Stop only repeated identical failures; changed arguments can recover.
		var failedToolThisTurn, failureSignature string
		for idx, r := range results {
			if !r.Ok {
				if failedToolThisTurn == "" {
					failedToolThisTurn = r.Name
					failureSignature = r.Name + "|" + toolCalls[idx].ArgsJSON + "|" + r.Error
				}
			}
		}
		if failedToolThisTurn != "" && failureSignature == lastErrSignature {
			consecutiveErrs++
		} else if failedToolThisTurn != "" {
			consecutiveErrs = 1
			lastErrTool = failedToolThisTurn
			lastErrSignature = failureSignature
		} else {
			consecutiveErrs = 0
			lastErrTool = ""
			lastErrSignature = ""
		}
		if consecutiveErrs >= 3 {
			s.mu.Lock()
			s.history = append(s.history, model.Message{
				Role:    "user",
				Content: fmt.Sprintf("Tool '%s' has failed %d times in a row. Stop using it. In 1-2 plain sentences tell the user what went wrong and suggest a different approach. No markers, no JSON.", lastErrTool, consecutiveErrs),
			})
			history := make([]model.Message, len(s.history))
			copy(history, s.history)
			s.mu.Unlock()
			explainCtx, explainCancel := context.WithTimeout(ctx, 60*time.Second)
			summary, sumErr := s.client.Send(explainCtx, s.model, history)
			explainCancel()
			var bail string
			if sumErr == nil {
				if calls, _, parseErr := model.ParseToolCallsDetailed(summary.Content); parseErr == nil && len(calls) == 0 {
					bail = cleanReply(summary.Content)
				}
			}
			if strings.TrimSpace(bail) == "" {
				bail = fmt.Sprintf("Tool '%s' kept failing. Try a different approach.", lastErrTool)
			}
			if onChunk != nil {
				onChunk(bail)
			}
			return bail, nil
		}
	}

	limitReached := stopReason == ""
	if limitReached {
		stopReason = "The step limit for this request has been reached."
	}
	s.mu.Lock()
	history := append([]model.Message(nil), s.history...)
	s.mu.Unlock()
	history = append(history, model.Message{Role: "user", Content: stopReason +
		" Give the best concise answer using the results already collected. If information is missing or the task is unfinished, say exactly what remains. Return plain answer text without tool calls."})
	explainCtx, cancelExplain := context.WithTimeout(ctx, 25*time.Second)
	explanation, err := s.client.Send(explainCtx, s.model, history)
	cancelExplain()
	answer := ""
	if err == nil {
		if calls, _, parseErr := model.ParseToolCallsDetailed(explanation.Content); parseErr == nil && len(calls) == 0 {
			answer = cleanReply(explanation.Content)
		}
	}
	if strings.TrimSpace(answer) == "" {
		answer = "I couldn't verify the result with the information gathered."
	}
	s.mu.Lock()
	s.history = append(s.history, model.Message{Role: "assistant", Content: answer})
	s.trimHistory()
	s.mu.Unlock()
	if limitReached {
		answer = "[MAX_ITERATIONS]\n" + answer
	}
	if onChunk != nil {
		onChunk(answer)
	}
	return answer, nil
}

func (s *AgentSession) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.history = []model.Message{{Role: "system", Content: buildSystemPrompt(s.registry, s.platform)}}
	if s.toolCache != nil {
		s.toolCache.Clear()
	}
	s.toolAttempts = map[string]int{}
	s.lastToolErr = map[string]string{}
	s.lastToolArgs = map[string]string{}
	s.turnCount = 0
	s.toolCallCount = 0
	s.autofixCount = 0
	s.errorCount = 0
	log.Printf("[AGENT] session reset")
}

func (s *AgentSession) HistoryLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.history)
}

func (s *AgentSession) SetDebugMode(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.debugMode = enabled
}

func (s *AgentSession) ClearTrace() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.traceLog = []TraceEntry{}
}

func (s *AgentSession) DumpTrace() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.traceLog) == 0 {
		return "Trace log is empty."
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "[Trace Log — %d entries]\n\n", len(s.traceLog))

	for i, entry := range s.traceLog {
		status := "OK"
		if entry.Error {
			status = "ERROR"
		}
		sb.WriteString(fmt.Sprintf("%d. %s (%v) %s\n", i+1, entry.Tool, entry.Duration, status))
		if entry.Args != "" && entry.Args != "{}" {
			sb.WriteString(fmt.Sprintf("   Args: %s\n", entry.Args))
		}
		if entry.Result != "" {
			result := entry.Result
			if len(result) > 150 {
				result = result[:150] + "..."
			}
			fmt.Fprintf(&sb, "   Result: %s\n", result)
		}
		sb.WriteString("\n")
	}

	return strings.TrimRight(sb.String(), "\n")
}

const (
	defaultMaxOutput   = 16 * 1024        // 16KB default cap for tool result body
	defaultToolTimeout = 30 * time.Second // wall-clock timeout per tool
	spillTTL           = time.Hour        // spill files cleaned up after this long
)

// wrapToolResult applies the per-tool MaxOutput cap. If the result exceeds the
// cap, the full result is spilled to a temp file (apexclaw-<tool>-*.txt) and
// the model sees a head/tail snippet plus the spill path so it can call
// read_tool_output for more.
//
// tg_send_* tools are exempted — their results are short status strings.
func wrapToolResult(toolName, result string, def *tools.ToolDef) string {
	if strings.HasPrefix(toolName, "tg_send_") {
		return result
	}
	cap := defaultMaxOutput
	if def != nil {
		switch {
		case def.MaxOutput < 0:
			return result
		case def.MaxOutput > 0:
			cap = def.MaxOutput
		}
	}
	if len(result) <= cap {
		return result
	}

	// Spill the full output to a temp file.
	pathNote := ""
	f, err := os.CreateTemp(os.TempDir(), "apexclaw-"+sanitizeToolName(toolName)+"-*.txt")
	if err != nil {
		pathNote = fmt.Sprintf("(spill failed: %v)", err)
	} else {
		if _, werr := f.Write([]byte(result)); werr != nil {
			pathNote = fmt.Sprintf("(spill write failed: %v)", werr)
			f.Close()
			os.Remove(f.Name())
		} else {
			f.Close()
			pathNote = "full output at " + f.Name()
			fname := f.Name()
			time.AfterFunc(spillTTL, func() { os.Remove(fname) })
		}
	}

	head := cap / 2
	tail := cap - head
	headEnd := utf8SafeBoundary(result, head, true)
	tailStart := utf8SafeBoundary(result, len(result)-tail, false)
	dropped := tailStart - headEnd
	return fmt.Sprintf("%s\n\n...(truncated %d bytes — %s)...\n\n%s",
		result[:headEnd], dropped, pathNote, result[tailStart:])
}

// utf8SafeBoundary walks i to the nearest UTF-8 rune boundary so we never
// split a multi-byte character. backward=true walks left; false walks right.
func utf8SafeBoundary(s string, i int, backward bool) int {
	if i <= 0 {
		return 0
	}
	if i >= len(s) {
		return len(s)
	}
	for i > 0 && i < len(s) && (s[i]&0xC0) == 0x80 {
		if backward {
			i--
		} else {
			i++
		}
	}
	return i
}

func sanitizeToolName(n string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, n)
}

// Legacy tools cannot stop in flight. Keep their existing timeout behavior.
func (s *AgentSession) executeToolSafely(ctx context.Context, def *tools.ToolDef, args map[string]any, senderID string) (out string) {
	timeout := def.Timeout
	if timeout == 0 {
		timeout = defaultToolTimeout
	}
	invoke := func() (result string) {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("[TOOL-PANIC] %s: %v", def.Name, r)
				result = fmt.Sprintf("Error: tool panicked: %v", r)
			}
		}()
		if def.ExecuteCancellable != nil {
			return def.ExecuteCancellable(ctx, args, senderID)
		}
		if def.ExecuteWithContext != nil {
			return def.ExecuteWithContext(args, senderID)
		}
		return def.Execute(args)
	}
	if def.ExecuteCancellable != nil {
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		if err := ctx.Err(); err != nil {
			return "Error: tool canceled before execution."
		}
		return invoke()
	}
	if timeout < 0 {
		return invoke()
	}

	done := make(chan string, 1)
	go func() { done <- invoke() }()

	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case res := <-done:
		return res
	case <-t.C:
		log.Printf("[TOOL-TIMEOUT] %s exceeded %v", def.Name, timeout)
		return toolTimeoutMessage(def.Name, timeout)
	}
}

func (s *AgentSession) executeTool(ctx context.Context, name, argsJSON, senderID string) string {
	t, ok := s.registry.Get(name)
	if !ok {
		return fmt.Sprintf("Error: unknown tool %q. Available: %s", name, strings.Join(s.registry.Names(), ", "))
	}
	realUserID := senderID
	if idx := strings.Index(senderID, ":"); idx != -1 {
		realUserID = senderID[:idx]
	}
	strippedID := strings.TrimPrefix(realUserID, "wa_")
	isOwner := realUserID == Cfg.OwnerID ||
		strippedID == Cfg.OwnerID ||
		(Cfg.WAOwnerID != "" && strippedID == Cfg.WAOwnerID)
	if t.Secure && !isOwner {
		Log.Debugf("access denied: user %q tried secure tool %q", realUserID, name)
		return fmt.Sprintf("Access denied: tool %q is restricted to the bot owner.", name)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil || args == nil {
		return "Error: tool arguments must be a valid JSON object"
	}
	if err := tools.ValidateArgs(t, args); err != nil {
		return "Error: " + err.Error()
	}

	// Telemetry: record attempt + previous error state.
	s.mu.Lock()
	s.toolAttempts[name]++
	attempt := s.toolAttempts[name]
	prevErr, hadErr := s.lastToolErr[name]
	prevArgs := s.lastToolArgs[name]
	s.mu.Unlock()

	// Cache check (skips non-cacheable tools and bypass requests).
	if cached, hit := s.toolCache.Get(name, argsJSON); hit {
		log.Printf("[TOOL] name=%s attempt=%d status=cache-hit duration=0ms", name, attempt)
		return wrapToolResult(name, cached, t)
	}

	start := time.Now()
	result := s.executeToolSafely(ctx, t, args, senderID)
	duration := time.Since(start)

	// Handle the __DEEPWORK:__ sentinel.
	if strings.HasPrefix(result, "__DEEPWORK:") {
		var n int
		rest := strings.TrimPrefix(result, "__DEEPWORK:")
		if idx := strings.Index(rest, "__\n"); idx != -1 {
			fmt.Sscanf(rest[:idx], "%d", &n)
			result = strings.TrimPrefix(rest, rest[:idx+3])
		}
		if n > 0 {
			plan, _ := args["plan"].(string)
			s.SetDeepWork(n, plan)
		}
	}

	// Telemetry: track error transitions for autofix detection.
	isErr := isToolError(result)
	status := "ok"
	msg := ""
	if isErr {
		status = "err"
		msg = truncStr(result, 120)
	}
	s.mu.Lock()
	if isErr {
		s.lastToolErr[name] = msg
		s.lastToolArgs[name] = argsJSON
		s.errorCount++
		if hadErr && argsJSON != prevArgs {
			s.autofixCount++
			log.Printf("[AUTOFIX] tool=%s prev_err=%q new_args=%s outcome=err",
				name, prevErr, truncStr(argsJSON, 200))
		}
	} else {
		if hadErr && argsJSON != prevArgs {
			s.autofixCount++
			delete(s.lastToolErr, name)
			delete(s.lastToolArgs, name)
			log.Printf("[AUTOFIX] tool=%s prev_err=%q new_args=%s outcome=ok",
				name, prevErr, truncStr(argsJSON, 200))
		} else if !hadErr {
			delete(s.lastToolErr, name)
			delete(s.lastToolArgs, name)
		}
	}
	s.mu.Unlock()

	log.Printf("[TOOL] name=%s attempt=%d status=%s duration=%dms msg=%q",
		name, attempt, status, duration.Milliseconds(), msg)

	// Cache successful results for cacheable tools.
	if !isErr {
		s.toolCache.Put(name, argsJSON, result)
	}

	// Debug trace.
	s.mu.Lock()
	debugMode := s.debugMode
	s.mu.Unlock()
	if debugMode {
		resultSnippet := result
		if len(resultSnippet) > 200 {
			resultSnippet = resultSnippet[:200] + "..."
		}
		entry := TraceEntry{
			Tool:     name,
			Args:     argsJSON,
			Result:   resultSnippet,
			Duration: duration,
			Error:    isErr,
		}
		s.mu.Lock()
		s.traceLog = append(s.traceLog, entry)
		s.mu.Unlock()
	}

	// Output capping — applied AFTER caching so cached entries also benefit
	// (we want every result the model sees to be size-bounded).
	return wrapToolResult(name, result, t)
}

func truncStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func isToolError(result string) bool {
	r := strings.TrimSpace(result)
	rl := strings.ToLower(r)
	// Only match on clear error prefixes — do NOT use Contains to avoid false positives
	// on tool results that happen to mention words like "failed" or "not found" in content.
	return strings.HasPrefix(rl, "error:") ||
		strings.HasPrefix(rl, "{\"error\"") ||
		strings.HasPrefix(rl, "[error]") ||
		strings.HasPrefix(rl, "fatal:") ||
		strings.HasPrefix(rl, "unknown tool") ||
		strings.HasPrefix(rl, "access denied") ||
		strings.HasPrefix(rl, "permission denied") ||
		strings.HasPrefix(rl, "restricted:") ||
		(len(r) < 300 && (strings.HasPrefix(rl, "failed to") || strings.HasPrefix(rl, "cannot ") || strings.HasPrefix(rl, "couldn't ")))
}

// toolLabel returns a short human-readable description of a tool call.
// Labels are public progress text. Never include tool arguments or error output.
func toolLabel(name, argsJSON string) string {
	if label := detailedToolLabel(name, argsJSON); label != "" {
		return label
	}
	switch name {
	case "exec", "exec_chain", "run_python":
		return "Running the required commands."
	case "read_file", "read_tool_output", "grep_file", "list_dir", "search_files", "github_read_file":
		return "Inspecting the files."
	case "write_file", "append_file", "edit_file", "create_dir", "delete_file", "move_file":
		return "Updating the files."
	case "web_fetch", "http_request", "tavily_extract", "tavily_search", "web_search":
		return "Checking sources."
	case "schedule_task", "cancel_task", "pause_task", "resume_task":
		return "Updating the schedule."
	case "system_info", "process_list":
		return "Checking the system."
	}
	if isTGSendTool(name) || name == "wa_send_message" || name == "wa_send_file" {
		return "Sending the result."
	}
	return "Working on your request."
}

var (
	reBrokenToolResultsFence = regexp.MustCompile("(?is)```tool_results\\s*.*?```")
	reBrokenBodyFence        = regexp.MustCompile("(?is)```body:[A-Za-z0-9_-]+\\s*.*?```")
)

func cleanReply(s string) string {
	for {
		start := strings.Index(s, "<think>")
		end := strings.Index(s, "</think>")
		if start == -1 || end == -1 || end < start {
			break
		}
		s = s[:start] + s[end+len("</think>"):]
	}
	if idx := strings.Index(s, "</think>"); idx != -1 {
		s = s[idx+len("</think>"):]
	}
	if idx := strings.Index(s, "<think>"); idx != -1 {
		head := strings.TrimSpace(s[:idx])
		tail := strings.TrimSpace(s[idx+len("<think>"):])
		if head != "" {
			s = head
		} else {
			s = tail
		}
	}
	s = reBrokenToolResultsFence.ReplaceAllString(s, "")
	s = reBrokenBodyFence.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

var GlobalRegistry = NewToolRegistry()

var agentSessions = struct {
	sync.RWMutex
	m map[string]*AgentSession
}{m: make(map[string]*AgentSession)}

const sessionIdleTTL = 2 * time.Hour

func init() {
	go func() {
		t := time.NewTicker(10 * time.Minute)
		defer t.Stop()
		for range t.C {
			now := time.Now().UnixNano()
			idleCutoff := now - int64(sessionIdleTTL)
			agentSessions.Lock()
			for k, s := range agentSessions.m {
				lastUsed := s.lastUsed.Load()
				if s.IsBusy() {
					continue
				}
				if lastUsed < idleCutoff {
					delete(agentSessions.m, k)
				}
			}
			agentSessions.Unlock()
		}
	}()
}

// tryGetAgentSession returns the existing session for key, or nil if none
// has been created yet. Unlike GetOrCreateAgentSession this never allocates.
func tryGetAgentSession(key string) *AgentSession {
	agentSessions.RLock()
	defer agentSessions.RUnlock()
	return agentSessions.m[key]
}

func GetOrCreateAgentSession(key string) *AgentSession {
	agentSessions.RLock()
	s, ok := agentSessions.m[key]
	agentSessions.RUnlock()
	if ok {
		s.lastUsed.Store(time.Now().UnixNano())
		return s
	}
	platform := "telegram"
	if strings.HasPrefix(key, "wa_") {
		platform = "whatsapp"
	}
	candidate := NewAgentSession(GlobalRegistry, Cfg.DefaultModel, platform)
	candidate.lastUsed.Store(time.Now().UnixNano())
	agentSessions.Lock()
	if existing, ok := agentSessions.m[key]; ok {
		agentSessions.Unlock()
		existing.lastUsed.Store(time.Now().UnixNano())
		return existing
	}
	agentSessions.m[key] = candidate
	agentSessions.Unlock()
	return candidate
}

func DeleteAgentSession(key string) {
	agentSessions.Lock()
	delete(agentSessions.m, key)
	agentSessions.Unlock()
}
