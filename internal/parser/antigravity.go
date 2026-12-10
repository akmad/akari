package parser

import (
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
)

// reduceAntigravity advances an Antigravity session over one raw region. The
// session file is brain/<conversation-id>/.system_generated/logs/transcript_full.jsonl:
// each line is one completed trajectory step (USER_INPUT, SYSTEM_MESSAGE,
// PLANNER_RESPONSE, or GENERIC tool output). Each PLANNER_RESPONSE is one API
// response carrying its own model, plaintext thinking, optional text content,
// tool_calls, and token usage; subsequent GENERIC steps carry the tool outputs
// in positional order (transcript_full.jsonl carries no call IDs).
func (r *reducer) reduceAntigravity(region []byte, base int64) error {
	return eachLine(region, base, func(line []byte, offset int64) error {
		if !gjson.ValidBytes(line) {
			return nil
		}
		e := gjson.ParseBytes(line)
		ts := parseTime(e.Get("created_at").String())
		r.observe(ts)

		switch e.Get("type").String() {
		case "USER_INPUT":
			r.antigravityPending = nil
			prompt, ctxText := antigravityUserPrompt(e.Get("content").String())
			if ctxText != "" {
				r.addContext(ctxText, ts)
			}
			if prompt != "" {
				r.addUser(prompt, ts)
			}

		case "SYSTEM_MESSAGE":
			r.antigravityPending = nil
			if c := strings.TrimSpace(e.Get("content").String()); c != "" {
				r.addSystem(c, ts)
			}

		case "PLANNER_RESPONSE":
			// Each PLANNER_RESPONSE is one API response, so close any earlier
			// assistant turn before opening this one and clear any unresolved
			// pending tool calls from a prior turn.
			r.closeTurn()
			r.antigravityPending = nil

			if rawModel := e.Get("model").String(); rawModel != "" {
				model, effort := antigravityModelID(rawModel)
				if model != "" {
					r.model = model
				}
				if effort != "" {
					r.d.Identity.ReasoningEffort = effort
				}
			}

			ord := r.ensureAssistant(ts)
			if think := e.Get("thinking").String(); think != "" {
				r.addOpenReasoning(think, len(think))
			}
			if text := e.Get("content").String(); text != "" {
				r.addOpenContent(text)
			}

			stepIdx := e.Get("step_index").Int()
			for _, tc := range e.Get("tool_calls").Array() {
				r.open.HasToolUse = true
				name := tc.Get("name").String()
				args := tc.Get("args")
				callUID := fmt.Sprintf("ag:%d:%d", stepIdx, r.openCalls)
				call := ToolCall{
					MessageOrdinal: ord,
					CallIndex:      r.openCalls,
					ToolName:       name,
					Category:       toolCategory(name),
					FilePath:       toolFilePath(args),
					CallUID:        callUID,
				}
				setToolInput(&call, args, "application/json")
				r.d.ToolCalls = append(r.d.ToolCalls, call)
				r.antigravityPending = append(r.antigravityPending, callUID)
				r.openCalls++
			}

			in := int(e.Get("input_tokens").Int())
			out := int(e.Get("output_tokens").Int())
			cacheRead := int(e.Get("cache_read_tokens").Int())
			if in > 0 || out > 0 || cacheRead > 0 {
				anchor := ord
				r.addUsage(Usage{
					MessageOrdinal: &anchor,
					Model:          r.model,
					Input:          in,
					Output:         out,
					CacheRead:      cacheRead,
					OccurredAt:     ts,
					DedupKey:       fmt.Sprintf("step:%d", stepIdx),
				}, offset)
			}

		case "GENERIC":
			if len(r.antigravityPending) == 0 {
				return nil
			}
			callUID := r.antigravityPending[0]
			r.antigravityPending = r.antigravityPending[1:]
			content := e.Get("content")
			status := e.Get("status").String()
			isErr := status == "ERROR" || status == "FAILED" || antigravityResultIsErr(content)
			r.applyResult(callUID, content, isErr)
		}
		return nil
	})
}

var (
	antigravityUserReqTag = regexp.MustCompile(`(?s)<user_request>\s*(.*?)\s*</user_request>`)
	antigravityOuterTag   = regexp.MustCompile(`(?s)<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)
)

// antigravityUserPrompt separates Antigravity/T3 injected framing
// (<t3_code_instructions>, <runtime_info>, <ADDITIONAL_METADATA>,
// <USER_SETTINGS_CHANGE>) from the human prompt inside <user_request> (T3) or
// <USER_REQUEST> (standalone Antigravity). Unwrapped prompts pass through
// unchanged as prompt with empty ctxText.
func antigravityUserPrompt(text string) (prompt, ctxText string) {
	if loc := antigravityUserReqTag.FindStringSubmatchIndex(text); loc != nil {
		prompt = strings.TrimSpace(text[loc[2]:loc[3]])
		rest := text[:loc[0]] + "\n" + text[loc[1]:]
		rest = strings.ReplaceAll(rest, "<USER_REQUEST>", "")
		rest = strings.ReplaceAll(rest, "</USER_REQUEST>", "")
		ctxText = strings.TrimSpace(rest)
		return prompt, ctxText
	}
	if loc := antigravityOuterTag.FindStringSubmatchIndex(text); loc != nil {
		prompt = strings.TrimSpace(text[loc[2]:loc[3]])
		rest := text[:loc[0]] + "\n" + text[loc[1]:]
		ctxText = strings.TrimSpace(rest)
		return prompt, ctxText
	}
	return strings.TrimSpace(text), ""
}

// antigravityModelID normalizes Antigravity's model identifier by stripping a
// trailing reasoning-effort suffix (-low, -medium, -high, -xhigh) so the model
// facet holds the canonical model name and the effort rides
// Identity.ReasoningEffort.
func antigravityModelID(raw string) (model, effort string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	lower := strings.ToLower(raw)
	for _, suffix := range []string{"-xhigh", "-high", "-medium", "-low"} {
		if strings.HasSuffix(lower, suffix) && len(raw) > len(suffix) {
			return raw[:len(raw)-len(suffix)], suffix[1:]
		}
	}
	return raw, ""
}

// antigravityBannerMaxBytes and antigravityBannerMaxLines bound the leading
// header scan on GENERIC tool outputs so error detection stays O(1) on both the
// buffered and streaming CAS paths.
const (
	antigravityBannerMaxBytes = 4096
	antigravityBannerMaxLines = 12
)

// antigravityResultIsErr reports whether a GENERIC tool result failed, reading
// a CAS sentinel's preserved status when the client already lifted the body and
// otherwise scanning the leading banner lines.
func antigravityResultIsErr(output gjson.Result) bool {
	if ref, ok := asCASRef(output); ok {
		return ref.IsError
	}
	return antigravityResultTextIsErr(blockText(output))
}

// antigravityResultReaderIsErr is the streaming twin of antigravityResultIsErr,
// used by the client locator before replacing a large GENERIC content body with
// a CAS sentinel so the sentinel keeps the failure status without buffering.
func antigravityResultReaderIsErr(r io.Reader) (bool, error) {
	prefix, err := io.ReadAll(io.LimitReader(r, antigravityBannerMaxBytes))
	if err != nil {
		return false, err
	}
	return antigravityResultTextIsErr(string(prefix)), nil
}

// antigravityResultTextIsErr inspects the leading lines of a GENERIC tool output
// for Antigravity's command exit-code banner ("Command exited with code N." /
// "The command exited with code N.") or an explicit error prefix.
func antigravityResultTextIsErr(text string) bool {
	if text == "" {
		return false
	}
	if len(text) > antigravityBannerMaxBytes {
		text = text[:antigravityBannerMaxBytes]
	}
	lines := strings.SplitN(text, "\n", antigravityBannerMaxLines+1)
	if len(lines) > antigravityBannerMaxLines {
		lines = lines[:antigravityBannerMaxLines]
	}
	for _, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "Created At:") || strings.HasPrefix(line, "Completed At:") {
			continue
		}
		for _, prefix := range []string{"Command exited with code ", "The command exited with code "} {
			if rest, ok := strings.CutPrefix(line, prefix); ok {
				rest = strings.TrimSuffix(strings.TrimSpace(rest), ".")
				if code, err := strconv.Atoi(rest); err == nil {
					return code != 0
				}
			}
		}
		if strings.HasPrefix(line, "Error:") || strings.HasPrefix(line, "Tool execution failed:") {
			return true
		}
		// Once past the header metadata and into normal output body, stop
		// scanning so incidental text like "Error:" inside a file read does not
		// misclassify a successful read_file result as an error.
		return false
	}
	return false
}
