# Notices

Raygent is AGPL-3.0 (see LICENSE). Its overhaul in December 2026 studied four agents at source. Raygent's code is its own Go. What it took from them:

* **Pi** (github.com/earendil-works/pi, 99807607b652): the phrases that tell a context overflow from other errors in `internal/llm/errors.go`.
* **Hermes Agent** (github.com/NousResearch/hermes-agent, e690392011af): part of the table of context windows in `internal/llm/windows.go`.
* **OpenCode** (github.com/anomalyco/opencode, f8dc65b3665e) and **Codex CLI** (github.com/openai/codex, f8cc658d4616): ideas for the shell, background work and the patch format, no code.

Pi: Copyright (c) 2026 Earendil Inc. Hermes Agent: Copyright (c) 2025 Nous Research. Both under the MIT License:

> Permission is hereby granted, free of charge, to any person obtaining a copy of this software and associated documentation files (the "Software"), to deal in the Software without restriction, including without limitation the rights to use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of the Software, and to permit persons to whom the Software is furnished to do so, subject to the following conditions:
>
> The above copyright notice and this permission notice shall be included in all copies or substantial portions of the Software.
>
> THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.

Fonts and speech engines keep their own licences (README, License).
