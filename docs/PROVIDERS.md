# Model providers

One table per role in `agent/config.toml`. `main` answers, `cheap` does memory and small work, `compaction` writes summaries. A role you leave out uses `main`.

```toml
[models.main]
provider = "anthropic"        # see below; leave out for an OpenAI-compatible endpoint
base_url = ""                 # the provider's own address when empty
model = "claude-opus-5-6"
key = "anthropic"             # an entry in the secrets file, never the key itself
reasoning_effort = "high"     # none, minimal, low, medium, high, xhigh, max; empty is the model's default
max_tokens = 0                # cap on one answer; 0 is the default
context_window = 0            # tokens; 0 finds it out
fallback = "cheap"            # optional, main only
```

| provider | API | default address |
|---|---|---|
| none | OpenAI-compatible Chat Completions, or Responses with `api = "responses"` | none |
| `anthropic` | Messages | `https://api.anthropic.com` |
| `google` | Gemini generateContent | `https://generativelanguage.googleapis.com` |
| `chatgpt` | Responses, paid by a ChatGPT plan after signing in; takes no key | `https://api.openai.com/v1` |

In Settings, pick the provider or type its address. The two vendor addresses above select their own API. Their OpenAI-compatible addresses (`https://api.anthropic.com/v1`, `.../v1beta/openai`) work as before. For a proxy that speaks one of these APIs, set `provider` in the file; saving another model on the same address keeps it.

A saved key goes only to the address it was saved for. Redirects are never followed.

## What every provider does the same

- **Retries.** A connection error, a 5xx, an overload, a rate limit, or a stream that dies before its first word is sent again up to 4 times: after 1, 2, 4 and 8 seconds, or as long as the server asks, up to a minute. The chat shows each retry. After the first word the call is not repeated here: the loop gets `llm.Error` with kind `retry` and the text so far.
- **Silence.** 5 minutes without a byte ends a stream (30 minutes for a server on your own network, which may be loading a model). A ping counts as life.
- **Errors** have a kind: `retry`, `overflow`, `quota`, `auth`, `invalid`. Messages are one line, at most 700 characters, without keys.
- **Endings** are normalized: `stop`, `length`, `tool_calls`, `refusal`, `continue`.
- **Tool calls** may come in pieces, without ids or indexes, or twice. Arguments with a trailing comma, raw line breaks in a string, or a code fence are repaired. Anything else that is not one JSON object stays as it is, and the tool reports the error. Nothing that was cut off is ever completed.
- **History** is made valid before sending: every call has one result, broken arguments become `{}`, ids are unique.
- **Reasoning** goes back unchanged to the same model at the same address (`llm.Message.State`), and to no other. It holds no copy of the visible text. If the text or calls were edited since, it is left out.
- **Optional fields** an endpoint refuses are left out after one failed request, until Raygent restarts. Your model and effort never are: you see that error.

## Per provider

- **Anthropic.** Adaptive thinking with summaries on Claude 4.6 and later; older models get a thinking budget when an effort is set. Efforts a model lacks become the nearest one it has. Cache marks sit on the tools, the system text and the last two user messages. After compaction, thinking that no longer fits is dropped by the API, not refused. `max_tokens` defaults to 64000.
- **Gemini.** Gemini 3 and later take a thinking level (low, medium, high), 2.5 a budget. A per-minute limit is retried; a per-day limit is `quota`.
- **Responses.** Encrypted reasoning and a cache key per conversation. A plan's limit never moves work to another model or a paid key.
- **Local servers** (Ollama, llama.cpp, LM Studio). Use their `/v1` address and no key.

## Context window

`context_window` wins, then a size the endpoint reported, then a built-in table (`llm.ContextWindow`), then 128000. For a model that is in no table, Raygent asks the endpoint in the background once a conversation passes 3000 tokens: the model list, and on your own network also llama.cpp's `/props`, Ollama's `/api/ps` and LM Studio's `/api/v0/models`. An overflow error that names the limit is remembered too. Changing the model removes the old model's `context_window`.

## Fallback

With `fallback = "cheap"`, that role's model answers while main's provider is unreachable or failing. The chat says so, and main is tried again after two minutes. It is not used for a rate limit, a used-up plan, a refusal or a wrong key. The conversation then goes to the other provider, so set it only if that is fine.

## Code

`internal/llm`: `call.go` (retry, idle), `sse.go`, `errors.go` (kinds), `repair.go` (arguments, history), `windows.go`. Adapters: `llm/openai`, `llm/anthropic`, `llm/google`, `chatgpt/responses.go`. `internal/cli/modelclient.go` adds windows and fallback. To add a provider, write a client whose `Stream` uses `llm.Call`, add it to `nativeClient` and to `config.go`.

Tests run against local fake servers. No live provider was called.
