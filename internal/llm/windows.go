package llm

import "strings"

// windows are the context windows of known model families, by the start of the model's name
// (without a "vendor/" prefix). The longest match wins. Sources, read December 2026: Anthropic's
// models overview, OpenAI's and Google's model pages, and for the rest the vendors' lists as kept
// in Hermes Agent's model metadata (MIT). An endpoint's own model list is asked for models that
// are not here, and context_window in config.toml always wins.
var windows = map[string]int{
	"claude-fable": 1_000_000, "claude-mythos": 1_000_000,
	"claude-opus-5": 1_000_000, "claude-sonnet-5": 1_000_000, "claude-haiku-5": 1_000_000,
	"claude-opus-4-6": 1_000_000, "claude-opus-4-7": 1_000_000, "claude-opus-4-8": 1_000_000, "claude-sonnet-4-6": 1_000_000,
	"claude": 200_000,

	"gpt-6": 1_050_000, "gpt-5.6": 1_050_000, "gpt-5.5": 1_050_000, "gpt-5.4": 1_050_000,
	"gpt-5.4-mini": 400_000, "gpt-5.4-nano": 400_000, "gpt-5": 400_000, "gpt-5.1-chat": 128_000,
	"gpt-4.1": 1_047_576, "gpt-4o": 128_000, "gpt-4-turbo": 128_000, "o1": 200_000, "o3": 200_000, "o4-mini": 200_000,

	"gemini": 1_048_576,

	"deepseek-v4": 1_000_000, "deepseek-chat": 1_000_000, "deepseek-reasoner": 1_000_000,
	"grok-4-fast": 2_000_000, "grok-4": 256_000, "grok-3": 131_072,
	"kimi-k3": 1_048_576, "kimi": 262_144,
	"glm-5.2": 1_048_576, "glm-5.3": 1_048_576, "glm-5": 202_752, "glm-4.7": 202_752, "glm-4.6": 202_752,
	"minimax-m3": 1_000_000, "minimax-m4": 1_000_000, "minimax": 204_800,
	"qwen3-coder-plus": 1_000_000,
}

// planWindows are what a ChatGPT plan serves, which is less than the same models' API windows
// (Codex's model list).
var planWindows = map[string]int{
	"gpt-6.2-sol": 500_000, "gpt-6.1-sol": 500_000, "gpt-6.1-terra": 500_000, "gpt": 272_000,
}

// ContextWindow is the known context window of model in tokens, 0 when it is unknown. Open
// models that people run themselves are left out on purpose: their window is whatever the local
// server was started with.
func ContextWindow(model string) int { return longest(windows, model) }

// PlanContextWindow is ContextWindow for models used through a ChatGPT plan.
func PlanContextWindow(model string) int { return longest(planWindows, model) }

func longest(table map[string]int, model string) int {
	m := strings.ToLower(model)
	m = m[strings.LastIndexByte(m, '/')+1:]
	m, _, _ = strings.Cut(m, ":")
	best, n := 0, 0
	for _, name := range []string{m, strings.ReplaceAll(m, ".", "-")} { // claude-opus-4.8 on some routers
		for prefix, w := range table {
			if len(prefix) > n && strings.HasPrefix(name, prefix) {
				best, n = w, len(prefix)
			}
		}
	}
	return best
}
