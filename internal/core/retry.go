package core

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"regexp"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/llm"
)

// Model calls fail for reasons that say nothing about the work: a dropped stream, a busy
// server, a laptop between networks. A failed call has added nothing to the history, so the
// engine repeats it. When a provider stays away the task pauses with everything saved and
// tries again later by itself.

const (
	maxCallRetries = 9 // about four minutes of trying before a pause
	modelSilence   = 10 * time.Minute
	maxAutoResumes = 6 // tries to pick up a task paused by an outage
)

// errOutage means the provider could not be reached for a while; errQuota that the plan or
// balance is used up. Both pause.
var (
	errOutage = errors.New("the model provider is not reachable")
	errQuota  = errors.New("the model plan or balance is used up")
)

var (
	overflowText  = regexp.MustCompile(`context_length|context length|maximum context|context window|prompt is too long|input is too long|too many tokens`)
	quotaText     = regexp.MustCompile(`insufficient_quota|usage limit|quota exceeded|billing_hard_limit`)
	transientText = regexp.MustCompile(`stream (?:ended|broke|closed)|unexpected eof|connection (?:reset|refused|closed)|broken pipe|no such host|server closed|goaway|overloaded|too many requests|(?:returned|answered|status|http) (?:429|500|502|503|504|529)\b|^reaching `)
)

// modelErrorKind classifies a failure. Adapters return *llm.Error; for errors without a kind
// it reads the usual transport failures and wordings.
func modelErrorKind(err error) llm.ErrorKind {
	if k := llm.KindOf(err); k != "" {
		return k
	}
	var ne net.Error
	if errors.As(err, &ne) || errors.Is(err, net.ErrClosed) {
		return llm.ErrRetry
	}
	low := strings.ToLower(err.Error())
	switch {
	case overflowText.MatchString(low):
		return llm.ErrOverflow
	case quotaText.MatchString(low):
		return llm.ErrQuota
	case transientText.MatchString(low):
		return llm.ErrRetry
	}
	return ""
}

func retryDelay(attempt int, err error) time.Duration {
	var e *llm.Error
	if errors.As(err, &e) && e.RetryAfter > 0 {
		return e.RetryAfter
	}
	d := min(500*time.Millisecond<<min(attempt, 8), time.Minute)
	return d + time.Duration(rand.Int64N(int64(d)/4+1))
}

// streamCall makes one model call, repeating it while the failure is worth it. Text streamed
// before a failure was shown but is not part of any message: after EvRetry a client drops the
// text since the last EvModelStart, and the next attempt opens with a new one.
func (a *Agent) streamCall(ctx context.Context, s *session, m Model, req llm.Request, onEvent func(llm.Event)) (*llm.Response, error) {
	for attempt := 0; ; attempt++ {
		s.emit(Event{Type: EvModelStart, Text: a.red.String(m.Name)})
		cctx, stop := context.WithCancelCause(ctx)
		silent := time.AfterFunc(modelSilence, func() {
			stop(&llm.Error{Kind: llm.ErrRetry, Err: errors.New("the model sent nothing for ten minutes")})
		})
		resp, err := m.Client.Stream(cctx, req, func(e llm.Event) {
			silent.Reset(modelSilence)
			onEvent(e)
		})
		silent.Stop()
		quiet := context.Cause(cctx)
		stop(nil)
		if err == nil {
			return resp, nil
		}
		if c := context.Cause(ctx); c != nil {
			return nil, c
		}
		if quiet != nil && llm.KindOf(quiet) != "" {
			err = quiet
		}
		switch modelErrorKind(err) {
		case llm.ErrRetry:
		case llm.ErrQuota:
			return nil, fmt.Errorf("%w: %w", errQuota, err)
		default:
			return nil, err
		}
		if attempt >= maxCallRetries {
			return nil, fmt.Errorf("%w after %d tries: %w", errOutage, attempt+1, err)
		}
		wait := retryDelay(attempt, err)
		if wait > 10*time.Minute {
			return nil, fmt.Errorf("%w until %s: %w", errOutage, a.now().Add(wait).Format(time.Kitchen), err)
		}
		s.emit(Event{Type: EvRetry, Text: a.red.String(fmt.Sprintf("Model call failed (%s). Trying again in %s, attempt %d of %d.", oneLine(err.Error(), 200), wait.Round(100*time.Millisecond), attempt+2, maxCallRetries+1))})
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, context.Cause(ctx)
		case <-timer.C:
		}
	}
}

// sideCall is a model call outside the conversation: no tools, one question, plain text back.
func (a *Agent) sideCall(ctx context.Context, s *session, t *task, m Model, role, system, prompt string, maxTokens int, limit time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if m.MaxTokens > 0 {
		maxTokens = min(maxTokens, m.MaxTokens)
	}
	start := time.Now()
	req := llm.Request{Model: m.Name, MaxTokens: maxTokens, ReasoningEffort: m.ReasoningEffort,
		Messages: []llm.Message{{Role: llm.RoleSystem, Content: system}, {Role: llm.RoleUser, Content: prompt}}}
	for attempt := 0; ; attempt++ {
		resp, err := m.Client.Stream(ctx, req, nil)
		if err == nil {
			a.recordUsage(s, t, role, m.Name, resp.Usage, time.Since(start), 0)
			return resp.Message.Content, nil
		}
		if ctx.Err() != nil || attempt >= 2 || modelErrorKind(err) != llm.ErrRetry {
			return "", err
		}
		timer := time.NewTimer(min(retryDelay(attempt, err), 20*time.Second))
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", ctx.Err()
		case <-timer.C:
		}
	}
}
