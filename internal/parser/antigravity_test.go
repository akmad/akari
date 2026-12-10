package parser

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAntigravityFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "antigravity.jsonl"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	s, err := Parse(AgentAntigravity, raw)
	if err != nil {
		t.Fatalf("Parse(antigravity): %v", err)
	}

	if s.StartedAt.IsZero() || s.EndedAt.IsZero() || !s.EndedAt.After(s.StartedAt) {
		t.Fatalf("unexpected time span: started=%v ended=%v", s.StartedAt, s.EndedAt)
	}
	if s.Identity.ReasoningEffort != "high" {
		t.Errorf("ReasoningEffort = %q, want %q", s.Identity.ReasoningEffort, "high")
	}

	// Expected messages:
	// 0: RoleContext (T3 framing)
	// 1: RoleUser ("Check why the auth test is failing")
	// 2: RoleAssistant (PLANNER_RESPONSE step 1, thinking + 2 tool calls)
	// 3: RoleSystem (SYSTEM_MESSAGE step 4)
	// 4: RoleAssistant (PLANNER_RESPONSE step 5, thinking + 1 edit_file)
	// 5: RoleAssistant (PLANNER_RESPONSE step 7, final reply)
	if len(s.Messages) != 6 {
		t.Fatalf("len(Messages) = %d, want 6: %+v", len(s.Messages), s.Messages)
	}
	if s.Messages[0].Role != RoleContext || !strings.Contains(s.Messages[0].Content, "<t3_code_instructions>") {
		t.Errorf("msg[0] = %+v, want RoleContext with t3_code_instructions", s.Messages[0])
	}
	if s.Messages[1].Role != RoleUser || s.Messages[1].Content != "Check why the auth test is failing" {
		t.Errorf("msg[1] = %+v, want RoleUser with extracted user_request", s.Messages[1])
	}
	if s.Messages[2].Role != RoleAssistant || s.Messages[2].Model != "gemini-4-neon" {
		t.Errorf("msg[2] = %+v, want assistant gemini-4-neon", s.Messages[2])
	}
	if !s.Messages[2].HasThinking || s.Messages[2].ThinkingBytes != len(s.Messages[2].ThinkingText) || s.Messages[2].ThinkingBytes == 0 {
		t.Errorf("msg[2] thinking = (%v, %d, %q)", s.Messages[2].HasThinking, s.Messages[2].ThinkingBytes, s.Messages[2].ThinkingText)
	}
	if !s.Messages[2].HasToolUse {
		t.Errorf("msg[2].HasToolUse = false, want true")
	}
	if s.Messages[3].Role != RoleSystem {
		t.Errorf("msg[3].Role = %q, want system", s.Messages[3].Role)
	}
	if s.Messages[5].Role != RoleAssistant || !strings.Contains(s.Messages[5].Content, "Fixed `Check()`") {
		t.Errorf("msg[5] = %+v, want final assistant answer", s.Messages[5])
	}

	// Tool calls & positional GENERIC pairing.
	if len(s.ToolCalls) != 3 {
		t.Fatalf("len(ToolCalls) = %d, want 3: %+v", len(s.ToolCalls), s.ToolCalls)
	}
	if tc := s.ToolCalls[0]; tc.ToolName != "read_file" || tc.Category != "read" || tc.FilePath != "/home/grace/code/my-app/auth.go" || tc.ResultStatus != "ok" || !strings.Contains(tc.ResultBody, "package auth") {
		t.Errorf("tool[0] = %+v, want read_file ok with FilePath", tc)
	}
	if tc := s.ToolCalls[1]; tc.ToolName != "run_command" || tc.Category != "bash" || tc.Detail != "go test ./auth/..." || tc.ResultStatus != "error" || !strings.Contains(tc.ResultBody, "FAIL: TestCheck") {
		t.Errorf("tool[1] = %+v, want run_command error with CommandLine detail", tc)
	}
	if tc := s.ToolCalls[2]; tc.ToolName != "edit_file" || tc.Category != "edit" || tc.FilePath != "/home/grace/code/my-app/auth.go" || tc.ResultStatus != "ok" {
		t.Errorf("tool[2] = %+v, want edit_file ok with FilePath", tc)
	}

	// Usage events.
	if len(s.UsageEvent) != 3 {
		t.Fatalf("len(UsageEvent) = %d, want 3", len(s.UsageEvent))
	}
	u0 := s.UsageEvent[0]
	if u0.Model != "gemini-4-neon" || u0.Input != 14000 || u0.Output != 280 || u0.CacheRead != 0 || u0.DedupKey != "step:1" {
		t.Errorf("usage[0] = %+v", u0)
	}
	if u0.MessageOrdinal == nil || *u0.MessageOrdinal != 2 {
		t.Errorf("usage[0].MessageOrdinal = %v, want 2", u0.MessageOrdinal)
	}
}

func TestAntigravityUserPromptVariants(t *testing.T) {
	// Standalone plain prompt (no XML framing).
	p, ctx := antigravityUserPrompt("Fix the modal dialog")
	if p != "Fix the modal dialog" || ctx != "" {
		t.Errorf("plain prompt = (%q, %q), want (%q, %q)", p, ctx, "Fix the modal dialog", "")
	}

	// Outer <USER_REQUEST> only.
	p, ctx = antigravityUserPrompt("<USER_REQUEST>\nHello world\n</USER_REQUEST>")
	if p != "Hello world" || ctx != "" {
		t.Errorf("outer-only prompt = (%q, %q), want (%q, %q)", p, ctx, "Hello world", "")
	}

	// Standalone <USER_REQUEST> followed by <ADDITIONAL_METADATA>.
	standalone := "<USER_REQUEST>\nFix the modal\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-09-26\n</ADDITIONAL_METADATA>"
	p, ctx = antigravityUserPrompt(standalone)
	if p != "Fix the modal" || !strings.Contains(ctx, "<ADDITIONAL_METADATA>") {
		t.Errorf("standalone with metadata = (%q, %q), want prompt=%q and metadata ctx", p, ctx, "Fix the modal")
	}

	// T3-wrapped prompt with instructions and runtime_info.
	wrapped := "<USER_REQUEST>\n<t3_code_instructions>rules</t3_code_instructions>\n<user_request>\nBuild feature\n</user_request><runtime_info>info</runtime_info>\n</USER_REQUEST>"
	p, ctx = antigravityUserPrompt(wrapped)
	if p != "Build feature" {
		t.Errorf("wrapped prompt = %q, want %q", p, "Build feature")
	}
	if !strings.Contains(ctx, "<t3_code_instructions>rules</t3_code_instructions>") || !strings.Contains(ctx, "<runtime_info>info</runtime_info>") {
		t.Errorf("wrapped ctx = %q, want both framing blocks", ctx)
	}
}

func TestAntigravityModelID(t *testing.T) {
	cases := []struct {
		in, model, effort string
	}{
		{"gemini-4-neon-high", "gemini-4-neon", "high"},
		{"gemini-4-neon-xhigh", "gemini-4-neon", "xhigh"},
		{"gemini-3.7-flash-low", "gemini-3.7-flash", "low"},
		{"gemini-4-carbon-medium", "gemini-4-carbon", "medium"},
		{"gemini-4-neon", "gemini-4-neon", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		m, e := antigravityModelID(c.in)
		if m != c.model || e != c.effort {
			t.Errorf("antigravityModelID(%q) = (%q, %q), want (%q, %q)", c.in, m, e, c.model, c.effort)
		}
	}
}

func TestAntigravityResultErrorDetection(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"exit 0", "Created At: t1\nCompleted At: t2\nCommand exited with code 0.\n\nCommand output:\nok", false},
		{"exit 127", "Created At: t1\nCompleted At: t2\nCommand exited with code 127.\n\nCommand output:\nnot found", true},
		{"the command exited 128", "Created At: t1\nCompleted At: t2\n\nThe command exited with code 128.\nOutput:", true},
		{"explicit error", "Created At: t1\nCompleted At: t2\nError: file not found", true},
		{"read_file with Error inside file", "Created At: t1\nCompleted At: t2\nShowing lines 1-2 of 2\n1: Error: not a tool failure", false},
	}
	for _, c := range cases {
		if got := antigravityResultTextIsErr(c.text); got != c.want {
			t.Errorf("%s: antigravityResultTextIsErr = %v, want %v", c.name, got, c.want)
		}
		gotReader, err := antigravityResultReaderIsErr(strings.NewReader(c.text))
		if err != nil || gotReader != c.want {
			t.Errorf("%s: antigravityResultReaderIsErr = (%v, %v), want (%v, nil)", c.name, gotReader, err, c.want)
		}
	}
}

func TestAntigravityUnpairedGenericAndExplicitErrorStatus(t *testing.T) {
	raw := strings.Join([]string{
		`{"step_index":0,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-10T11:32:00Z","content":"orphan output"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-10T11:32:01Z","model":"gemini-4-neon","tool_calls":[{"name":"write_file","args":{"Path":"/tmp/a.txt","Content":"hi"}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"ERROR","created_at":"2026-12-10T11:32:02Z","content":"permission denied"}`,
	}, "\n") + "\n"

	s, err := Parse(AgentAntigravity, []byte(raw))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(s.ToolCalls) != 1 {
		t.Fatalf("len(ToolCalls) = %d, want 1", len(s.ToolCalls))
	}
	if s.ToolCalls[0].Category != "write" || s.ToolCalls[0].ResultStatus != "error" || s.ToolCalls[0].ResultBody != "permission denied" {
		t.Errorf("tool[0] = %+v, want write error", s.ToolCalls[0])
	}
}
