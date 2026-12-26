package llm

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// RepairArguments returns tool-call arguments as a valid JSON object. It fixes only slips that
// have one reading: nothing at all, a code fence, a trailing comma, raw line breaks inside a
// string, an object sent as a JSON string or sent twice. Text that was cut off or is broken in
// any other way comes back unchanged with an error, so no tool ever runs on a guess.
func RepairArguments(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "null" {
		return "{}", nil
	}
	if isObject(s) {
		return raw, nil
	}
	if strings.HasPrefix(s, "```") && strings.HasSuffix(s, "```") && len(s) > 6 {
		s = strings.TrimSuffix(strings.TrimPrefix(s, "```"), "```")
		if first, rest, ok := strings.Cut(s, "\n"); ok && !strings.Contains(first, "{") {
			s = rest
		}
		s = strings.TrimSpace(s)
	}
	var inner string
	if json.Unmarshal([]byte(s), &inner) == nil {
		s = strings.TrimSpace(inner)
	}
	for _, c := range []string{s, tidyJSON(s)} {
		if isObject(c) {
			return c, nil
		}
		if once, ok := repeated(c); ok {
			return once, nil
		}
	}
	return raw, argumentsError(s)
}

func argumentsError(s string) error {
	var v any
	err := json.Unmarshal([]byte(s), &v)
	var se *json.SyntaxError
	switch {
	case err == nil:
		return errors.New("the arguments must be one JSON object")
	case errors.As(err, &se) && se.Offset >= int64(len(s)):
		return errors.New("the arguments end too early: the JSON object is not closed")
	case errors.As(err, &se):
		from := max(int(se.Offset)-20, 0)
		return fmt.Errorf("the arguments are not valid JSON near %q: %v", strings.ToValidUTF8(s[from:se.Offset], ""), err)
	}
	return fmt.Errorf("the arguments are not valid JSON: %v", err)
}

func isObject(s string) bool {
	return strings.HasPrefix(strings.TrimSpace(s), "{") && json.Valid([]byte(s))
}

// repeated finds one object sent more than once, or after an empty placeholder object.
func repeated(s string) (string, bool) {
	if !strings.HasPrefix(s, "{") {
		return "", false
	}
	dec := json.NewDecoder(strings.NewReader(s))
	var kept json.RawMessage
	for dec.More() {
		var v json.RawMessage
		if dec.Decode(&v) != nil || v[0] != '{' {
			return "", false
		}
		if kept == nil || string(kept) == "{}" {
			kept = append(json.RawMessage(nil), v...)
		} else if !bytes.Equal(kept, v) {
			return "", false
		}
	}
	return string(kept), kept != nil
}

// tidyJSON escapes raw control characters inside strings and drops commas before a closing
// bracket.
func tidyJSON(s string) string {
	var b strings.Builder
	inString, escaped := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			if c < 0x20 {
				switch c {
				case '\n':
					b.WriteString(`\n`)
				case '\r':
					b.WriteString(`\r`)
				case '\t':
					b.WriteString(`\t`)
				default:
					fmt.Fprintf(&b, `\u%04x`, c)
				}
				continue
			}
			b.WriteByte(c)
			continue
		}
		if c == '"' {
			inString = true
		}
		if c == ',' {
			rest := strings.TrimLeft(s[i+1:], " \t\r\n")
			if strings.HasPrefix(rest, "}") || strings.HasPrefix(rest, "]") {
				continue
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}

// WireArguments is what goes back to a provider for a past call: strict servers refuse a history
// with broken JSON in it, and the tool's error beside it already says what was wrong.
func WireArguments(raw string) string {
	if s, err := RepairArguments(raw); err == nil {
		return s
	}
	return "{}"
}

// FinishCalls repairs the arguments of an answer's calls and gives each an id of its own. A
// call without a name, or an answer cut at its limit, keeps what arrived.
func FinishCalls(calls []ToolCall, finish string) []ToolCall {
	seen := map[string]bool{}
	var out []ToolCall
	for _, c := range calls {
		if c.Name == "" && c.ID == "" && strings.TrimSpace(c.Arguments) == "" {
			continue // a hole left by a server that skipped an index
		}
		if finish != FinishLength {
			if s, err := RepairArguments(c.Arguments); err == nil {
				c.Arguments = s
			}
		}
		if c.ID == "" || seen[c.ID] {
			var b [9]byte
			_, _ = rand.Read(b[:])
			c.ID = "call_" + hex.EncodeToString(b[:])
		}
		seen[c.ID] = true
		out = append(out, c)
	}
	return out
}

var badIDChars = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// Pair makes a history every provider accepts: each tool call has exactly one result directly
// after its message, in order, results without a call become plain text, and ids are unique in the
// conversation. plainIDs also makes ids short and free of punctuation, for providers that check
// them; others get theirs back as sent, since some models read them. The result is the same for
// the same history, so prompt caches hold. msgs is not changed.
func Pair(msgs []Message, plainIDs bool) []Message {
	out := make([]Message, 0, len(msgs))
	used := map[string]bool{}
	for i := 0; i < len(msgs); i++ {
		m := msgs[i]
		if m.Role == RoleTool {
			out = append(out, Message{Role: RoleUser, Content: "[Result of an earlier tool call]\n" + m.Content})
			continue
		}
		if m.Role != RoleAssistant || len(m.ToolCalls) == 0 {
			out = append(out, m)
			continue
		}
		calls := make([]ToolCall, len(m.ToolCalls))
		results := make([]Message, len(m.ToolCalls))
		byID := map[string][]int{}
		for j, c := range m.ToolCalls {
			byID[c.ID] = append(byID[c.ID], j)
			c.Arguments = WireArguments(c.Arguments)
			id := c.ID
			if plainIDs {
				if id = badIDChars.ReplaceAllString(id, "_"); len(id) > 58 {
					id = id[:58]
				}
			}
			if id == "" {
				id = "call"
			}
			base := id
			for n := 2; used[id]; n++ {
				id = fmt.Sprintf("%s_%d", base, n)
			}
			used[id] = true
			c.ID = id
			calls[j] = c
			results[j] = Message{Role: RoleTool, ToolCallID: id, Error: true, Content: "No result was recorded for this call. It may not have run."}
		}
		m.ToolCalls = calls
		out = append(out, m)
		for i+1 < len(msgs) && msgs[i+1].Role == RoleTool {
			r := msgs[i+1]
			q := byID[r.ToolCallID]
			if len(q) == 0 {
				break
			}
			i++
			byID[r.ToolCallID] = q[1:]
			r.ToolCallID = calls[q[0]].ID
			results[q[0]] = r
		}
		out = append(out, results...)
	}
	return out
}

// CacheKey is a conversation id in a form every provider takes as a cache key: at most 64 plain
// characters, "" when there is none.
func CacheKey(id string) string {
	id = badIDChars.ReplaceAllString(id, "_")
	if len(id) > 64 {
		sum := sha256.Sum256([]byte(id))
		id = hex.EncodeToString(sum[:])
	}
	return id
}
