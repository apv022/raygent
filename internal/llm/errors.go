package llm

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// APIError is what an endpoint said when it refused or failed a call. It never holds a key.
type APIError struct {
	Status int    // HTTP status; 0 for an error inside a stream
	Code   string // the endpoint's own code or error type
	Body   string // the message, shortened and redacted
	Hint   string // what to change, when known
}

func (e *APIError) Error() string {
	msg := "model endpoint returned " + strconv.Itoa(e.Status)
	if e.Status == 0 {
		msg = "the model endpoint failed during its answer"
	}
	body := e.Body
	if body == "" {
		body = e.Code
	}
	if body == "" {
		body = http.StatusText(e.Status)
	}
	if body != "" {
		msg += ": " + body
	}
	if e.Hint != "" {
		msg += " (" + e.Hint + ")"
	}
	return msg
}

const (
	maxErrorRead    = 64 << 10
	maxErrorMessage = 700
	maxRetryAfter   = 7 * 24 * time.Hour
)

var secretPattern = regexp.MustCompile(`(?i)\b(?:sk|pk|rk|gsk|xai|key)-[A-Za-z0-9_\-*.]{8,}|\bAIza[A-Za-z0-9_\-]{10,}|\bya29\.[A-Za-z0-9_\-.]{10,}|\beyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-.]+|\bBearer\s+[A-Za-z0-9_\-.=]{8,}|([?&](?:api_?key|key|token)=)[^&\s"']+`)

// CleanError makes text from an endpoint safe to show: one line, bounded, without the given
// secrets or anything that looks like a key.
func CleanError(s string, secrets ...string) string {
	for _, k := range secrets {
		if len(k) >= 4 {
			s = strings.ReplaceAll(s, k, "[key]")
		}
	}
	s = secretPattern.ReplaceAllString(s, "${1}[key]")
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxErrorMessage {
		s = strings.ToValidUTF8(s[:maxErrorMessage], "") + "…"
	}
	return s
}

// errorBody is the union of the shapes endpoints use for errors.
type errorBody struct {
	Code     string
	Type     string
	Message  string
	ResetsIn float64 // seconds
}

func looseString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}

func parseErrorBody(b []byte) errorBody {
	var out errorBody
	var arr []json.RawMessage
	if json.Unmarshal(b, &arr) == nil && len(arr) > 0 { // Google wraps some errors in a list
		b = arr[0]
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(b, &top) != nil {
		if s := strings.TrimSpace(string(b)); !strings.HasPrefix(s, "<") { // not an HTML page
			out.Message = s
		}
		return out
	}
	m := top
	if raw, ok := top["error"]; ok {
		var inner map[string]json.RawMessage
		if json.Unmarshal(raw, &inner) == nil && inner != nil {
			m = inner
		} else {
			out.Message = looseString(raw)
		}
	}
	first := func(keys ...string) string {
		for _, k := range keys {
			if s := looseString(m[k]); s != "" {
				return s
			}
		}
		return ""
	}
	out.Code, out.Type = first("code"), first("type", "status")
	if msg := first("message", "detail", "msg"); msg != "" {
		out.Message = msg
	}
	if out.Message == "" {
		out.Message = strings.TrimSpace(string(b))
	}
	if v, err := strconv.ParseFloat(first("resets_in_seconds"), 64); err == nil {
		out.ResetsIn = v
	} else if v, err := strconv.ParseFloat(first("resets_at"), 64); err == nil && v > 1e9 {
		out.ResetsIn = time.Until(time.Unix(int64(v), 0)).Seconds()
	}
	// OpenRouter puts the provider's own words here.
	var meta struct {
		Raw string `json:"raw"`
	}
	if json.Unmarshal(m["metadata"], &meta) == nil && meta.Raw != "" {
		out.Message += " " + meta.Raw
	}
	return out
}

var (
	overflowPattern = regexp.MustCompile(`(?i)prompt (?:is )?too long|prompt exceeds max length|request_too_large|input is too long|exceeds? the (?:model'?s )?context window|context window exceeded|exceeds (?:the )?(?:model'?s )?maximum context length|maximum context length is|input token count.*exceeds the maximum|maximum prompt length is|reduce the length of the messages|maximum allowed input length|longer than the model'?s context length|exceeds the available context size|greater than the context length|context window exceeds limit|exceeded model token limit|maximum context length|configured context size|model_context_window_exceeded|range of input length should be|context[_ ](?:length|size)[_ ]exceeded|exceed_context_size|too many tokens|input length and .?max_tokens.? exceed context limit`)
	throttlePattern = regexp.MustCompile(`(?i)rate.?limit|too many requests|throttl|tokens per (?:minute|day)`)
	quotaPattern    = regexp.MustCompile(`(?i)insufficient_quota|insufficient[ _](?:balance|credits|funds)|credit balance is too low|out of (?:budget|credits)|quota exceeded|exceeded your current quota|billing|usage[ _]limit|usage limit reached|subscription_sharing_(?:usage_limit|workplace)|payment required`)
	authPattern     = regexp.MustCompile(`(?i)api[ _]key not valid|(?:invalid|incorrect)[ _](?:x-)?api[ _-]key|authentication_error|invalid_api_key|token_expired|unauthenticated`)
	busyPattern     = regexp.MustCompile(`(?i)overloaded|server_error|server_is_overloaded|slow_down|internal_?error|api_error|timeout_error|temporarily|unavailable|at capacity|try again|timed? ?out`)
	badPattern      = regexp.MustCompile(`(?i)invalid_request|invalid_prompt|invalid_argument|not_found|unsupported|model_not_found|failed_precondition`)
	limitPattern    = regexp.MustCompile(`(?i)(?:maximum context length (?:is|of)|context length of|context size(?: is)?|context window of|> |maximum prompt length is|exceeds the maximum number of tokens allowed) *\(?([\d,]{4,})`)
	nCtxPattern     = regexp.MustCompile(`"n_ctx"\s*:\s*(\d{3,})`)
	tryAgainPattern = regexp.MustCompile(`(?i)(?:try again|retry) in ([\d.]+) ?(ms|s|m)?`)
)

// Classify turns what an endpoint answered into an Error. status 0 means an error event inside a
// stream that had started well.
func Classify(status int, h http.Header, body []byte, secrets ...string) *Error {
	b := parseErrorBody(body)
	code := b.Code
	if n, err := strconv.Atoi(code); err == nil && n >= 400 && n < 600 {
		if status == 0 {
			status = n // OpenRouter sends the HTTP status as the code of an error in a stream
		}
		code = ""
	}
	if code == "" {
		code = b.Type
	}
	api := &APIError{Status: status, Code: CleanError(code, secrets...), Body: CleanError(b.Message, secrets...)}
	e := &Error{Status: status, Err: api}
	text := b.Code + " " + b.Type + " " + b.Message
	throttled := throttlePattern.MatchString(text)
	switch {
	case status == http.StatusRequestEntityTooLarge, overflowPattern.MatchString(text) && !throttled && status != http.StatusTooManyRequests:
		e.Kind = ErrOverflow
		e.Limit = contextLimit(string(body), b.Message)
	case status == http.StatusPaymentRequired, quotaPattern.MatchString(text) && (status == 0 || status == 400 || status == 403 || status == 429):
		e.Kind = ErrQuota
	case status == http.StatusUnauthorized, status == http.StatusForbidden && !throttled, authPattern.MatchString(text) && status < 500:
		e.Kind = ErrAuth
	case status == http.StatusTooManyRequests, status == http.StatusRequestTimeout, status == http.StatusConflict,
		status == http.StatusTooEarly, status >= 500 && status != http.StatusNotImplemented, throttled && status == http.StatusForbidden:
		e.Kind = ErrRetry
	case status == 0 && (throttled || busyPattern.MatchString(text) || !badPattern.MatchString(text)):
		e.Kind = ErrRetry
	default:
		e.Kind = ErrInvalid
	}
	if e.Kind == ErrRetry || e.Kind == ErrQuota {
		e.RetryAfter = retryAfter(h, b)
	}
	return e
}

// contextLimit reads the window an overflow message names; 0 when it names none.
func contextLimit(body, msg string) int {
	m := nCtxPattern.FindStringSubmatch(body)
	if m == nil {
		m = limitPattern.FindStringSubmatch(msg)
	}
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.ReplaceAll(m[1], ",", ""))
	if n < 512 || n > 20_000_000 {
		return 0
	}
	return n
}

func retryAfter(h http.Header, b errorBody) time.Duration {
	d := time.Duration(0)
	if ms, err := strconv.ParseFloat(strings.TrimSpace(h.Get("Retry-After-Ms")), 64); err == nil {
		d = time.Duration(ms * float64(time.Millisecond))
	} else if v := strings.TrimSpace(h.Get("Retry-After")); v != "" {
		if s, err := strconv.ParseFloat(v, 64); err == nil {
			d = seconds(s)
		} else if t, err := http.ParseTime(v); err == nil {
			d = time.Until(t)
		}
	} else if b.ResetsIn > 0 {
		d = seconds(b.ResetsIn)
	} else if m := tryAgainPattern.FindStringSubmatch(b.Message); m != nil {
		if s, err := strconv.ParseFloat(strings.TrimRight(m[1], "."), 64); err == nil {
			switch m[2] {
			case "ms":
				d = seconds(s / 1000)
			case "m":
				d = seconds(s * 60)
			default:
				d = seconds(s)
			}
		}
	}
	return min(max(d, 0), maxRetryAfter)
}

func seconds(s float64) time.Duration {
	if !(s > 0) { // also NaN
		return 0
	}
	return time.Duration(min(s, maxRetryAfter.Seconds()) * float64(time.Second))
}

// httpError reads and classifies a non-2xx answer; it closes nothing.
func httpError(resp *http.Response, secrets ...string) (*Error, []byte) {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorRead))
	return Classify(resp.StatusCode, resp.Header, b, secrets...), b
}

// transportError classifies a request that got no answer. The URL is left out: only the host is
// of use to the owner.
func transportError(host string, err error) *Error {
	kind := ErrRetry
	var ca x509.UnknownAuthorityError
	var ch x509.HostnameError
	var ci x509.CertificateInvalidError
	var cv *tls.CertificateVerificationError
	var rh tls.RecordHeaderError
	if errors.As(err, &ca) || errors.As(err, &ch) || errors.As(err, &ci) || errors.As(err, &cv) || errors.As(err, &rh) ||
		strings.Contains(err.Error(), "unsupported protocol scheme") {
		kind = ErrInvalid
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err // the outer error repeats the whole URL
	}
	return &Error{Kind: kind, Err: fmt.Errorf("reaching %s: %w", host, err)}
}
