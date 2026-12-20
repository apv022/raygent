// Package chatgptmock is a local stand-in for the ChatGPT sign-in issuer and the Responses API,
// for tests only: synthetic accounts and tokens, no network beyond loopback.
package chatgptmock

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Server is the mock. Change its fields between requests to script failures.
type Server struct {
	*httptest.Server

	mu sync.Mutex
	// Deny makes the consent screen answer access_denied.
	Deny bool
	// DropDirect leaves chatgpt.tokens.use.direct out of the granted scopes.
	DropDirect bool
	// BadNonce signs ID tokens with a wrong nonce.
	BadNonce bool
	// AccessTTL is the lifetime reported for access tokens (default an hour).
	AccessTTL time.Duration
	// Quota makes /responses answer 429 subscription_sharing_usage_limit_exceeded.
	Quota bool
	// Unavailable makes /responses answer 503 subscription_sharing_usage_unavailable.
	Unavailable bool
	// Models are the models the plan offers (visibility "list").
	Models        []string
	ModernCatalog bool

	key      *rsa.PrivateKey
	clientID string
	codes    map[string]codeInfo
	access   map[string]bool // valid access tokens
	refresh  map[string]bool // valid refresh tokens; used ones are false
	n        int
	// Seen records what arrived, for assertions.
	Seen Seen
}

// Seen is what the mock was sent.
type Seen struct {
	Authorize     []url.Values
	Token         []url.Values
	Revoked       []url.Values
	Responses     []map[string]any
	Authorization []string
}

type codeInfo struct {
	challenge, redirect, nonce, client string
}

// New starts the mock on a loopback port.
func New() *Server {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	s := &Server{key: key, clientID: "app_raygent_test_1", codes: map[string]codeInfo{}, access: map[string]bool{},
		refresh: map[string]bool{}, Models: []string{"gpt-test"}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", s.discovery)
	mux.HandleFunc("GET /jwks", s.jwks)
	mux.HandleFunc("GET /api/accounts/authorize", s.authorize)
	mux.HandleFunc("POST /api/accounts/oauth/token", s.token)
	mux.HandleFunc("POST /oauth/revoke", s.revoke)
	mux.HandleFunc("POST /v1/responses", s.responses)
	mux.HandleFunc("GET /v1/models", s.models)
	s.Server = httptest.NewServer(mux)
	return s
}

// ClientID is the id the mock issues to the first dynamic registration.
func (s *Server) ClientID() string { return s.clientID }

// ExpireAccess makes every access token so far invalid (the API answers 401).
func (s *Server) ExpireAccess() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.access = map[string]bool{}
}

// RevokeAll ends the sign-in on the service side (as "Disconnect" in ChatGPT Settings would).
func (s *Server) RevokeAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.access, s.refresh = map[string]bool{}, map[string]bool{}
}

// Set runs f under the mock's lock, to change its knobs safely.
func (s *Server) Set(f func(*Server)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

// Snapshot returns a copy of what was seen.
func (s *Server) Snapshot() Seen {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Seen
}

func (s *Server) nextLocked(prefix string) string {
	s.n++
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%s-%d-%x", prefix, s.n, b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) discovery(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]string{"issuer": s.URL, "authorization_endpoint": s.URL + "/api/accounts/authorize",
		"token_endpoint": s.URL + "/api/accounts/oauth/token", "revocation_endpoint": s.URL + "/oauth/revoke", "jwks_uri": s.URL + "/jwks"})
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (s *Server) jwks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "k1", "alg": "RS256", "use": "sig",
		"n": b64(s.key.N.Bytes()), "e": b64(big.NewInt(int64(s.key.E)).Bytes())}}})
}

// authorize stands in for the browser consent: it redirects straight back.
func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Seen.Authorize = append(s.Seen.Authorize, q)
	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || back.Hostname() != "127.0.0.1" || back.Path != "/auth/callback" {
		http.Error(w, "bad redirect_uri", 400)
		return
	}
	v := url.Values{"state": {q.Get("state")}}
	switch {
	case s.Deny:
		v.Set("error", "access_denied")
	case q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "":
		v.Set("error", "invalid_request")
	case q.Get("client_id") != "dynamic_agent_client" && q.Get("client_id") != s.clientID:
		v.Set("error", "invalid_client")
	case q.Get("client_id") == "dynamic_agent_client" && (q.Get("agent_name_hint") == "" || !strings.HasPrefix(q.Get("ext_agent_host_id"), "urn:uuid:")):
		v.Set("error", "invalid_request")
	default:
		code := s.nextLocked("code")
		s.codes[code] = codeInfo{challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri"), nonce: q.Get("nonce"), client: s.clientID}
		v.Set("code", code)
		v.Set("client_id", s.clientID)
	}
	back.RawQuery = v.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func (s *Server) idToken(aud, nonce string) string {
	h := b64([]byte(`{"alg":"RS256","kid":"k1","typ":"JWT"}`))
	if s.BadNonce {
		nonce = "not-" + nonce
	}
	c, _ := json.Marshal(map[string]any{"iss": s.URL, "sub": "user-test-1", "aud": aud, "exp": time.Now().Add(time.Hour).Unix(),
		"iat": time.Now().Unix(), "nonce": nonce, "email": "owner@example.test"})
	p := b64(c)
	sum := sha256.Sum256([]byte(h + "." + p))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, sum[:])
	return h + "." + p + "." + b64(sig)
}

func (s *Server) issueLocked(nonce string) map[string]any {
	at, rt := s.nextLocked("at"), s.nextLocked("rt")
	s.access[at], s.refresh[rt] = true, true
	scope := "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct"
	if s.DropDirect {
		scope = "openid profile email offline_access"
	}
	ttl := s.AccessTTL
	if ttl == 0 {
		ttl = time.Hour
	}
	out := map[string]any{"access_token": at, "refresh_token": rt, "token_type": "Bearer", "expires_in": int(ttl / time.Second), "scope": scope}
	if nonce != "" {
		out["id_token"] = s.idToken(s.clientID, nonce)
	}
	return out
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f := r.PostForm
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Seen.Token = append(s.Seen.Token, f)
	if f.Get("client_id") != s.clientID {
		writeJSON(w, 401, map[string]string{"error": "invalid_client"})
		return
	}
	if f.Get("resource") != "https://api.openai.com/v1" {
		writeJSON(w, 400, map[string]string{"error": "invalid_target"})
		return
	}
	switch f.Get("grant_type") {
	case "authorization_code":
		ci, ok := s.codes[f.Get("code")]
		delete(s.codes, f.Get("code"))
		sum := sha256.Sum256([]byte(f.Get("code_verifier")))
		if !ok || ci.redirect != f.Get("redirect_uri") || b64(sum[:]) != ci.challenge {
			writeJSON(w, 400, map[string]string{"error": "invalid_grant"})
			return
		}
		writeJSON(w, 200, s.issueLocked(ci.nonce))
	case "refresh_token":
		if f.Get("scope") != "" {
			writeJSON(w, 400, map[string]string{"error": "invalid_scope"})
			return
		}
		valid, known := s.refresh[f.Get("refresh_token")]
		switch {
		case !known:
			writeJSON(w, 400, map[string]string{"error": "refresh_token_invalidated"})
			return
		case !valid:
			writeJSON(w, 400, map[string]string{"error": "refresh_token_reused"})
			return
		}
		s.refresh[f.Get("refresh_token")] = false // rotates
		writeJSON(w, 200, s.issueLocked(""))
	default:
		writeJSON(w, 400, map[string]string{"error": "unsupported_grant_type"})
	}
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Seen.Revoked = append(s.Seen.Revoked, r.PostForm)
	if r.PostForm.Get("token_type_hint") == "refresh_token" {
		delete(s.refresh, r.PostForm.Get("token"))
		s.access = map[string]bool{}
	}
	w.WriteHeader(200)
}

func (s *Server) authed(w http.ResponseWriter, r *http.Request) bool {
	a := r.Header.Get("Authorization")
	s.Seen.Authorization = append(s.Seen.Authorization, a)
	if !s.access[strings.TrimPrefix(a, "Bearer ")] {
		writeJSON(w, 401, map[string]string{"detail": "Unauthorized"})
		return false
	}
	return true
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.authed(w, r) {
		return
	}
	data := []map[string]any{{"id": "hidden-internal", "visibility": "hide"}}
	for _, m := range s.Models {
		data = append(data, map[string]any{"id": m, "visibility": "list", "supported_reasoning_levels": []map[string]string{
			{"effort": "low", "description": "Low"}, {"effort": "high", "description": "High"},
		}})
	}
	if s.ModernCatalog {
		for _, m := range data {
			m["slug"] = m["id"]
			m["display_name"] = "Plan " + m["id"].(string)
			delete(m, "id")
		}
		writeJSON(w, 200, map[string]any{"models": data})
		return
	}
	writeJSON(w, 200, map[string]any{"data": data})
}

func planErr(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": code, "type": "subscription_sharing"}})
}

// responses answers with text, or calls the first offered tool once when the input doesn't yet
// end with a tool's output.
func (s *Server) responses(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	s.Seen.Responses = append(s.Seen.Responses, body)
	ok := s.authed(w, r)
	quota, unavailable, models := s.Quota, s.Unavailable, append([]string(nil), s.Models...)
	s.mu.Unlock()
	if !ok {
		return
	}
	model, _ := body["model"].(string)
	switch {
	case quota:
		planErr(w, 429, "subscription_sharing_usage_limit_exceeded")
		return
	case unavailable:
		planErr(w, 503, "subscription_sharing_usage_unavailable")
		return
	case !contains(models, model):
		writeJSON(w, 404, map[string]any{"error": map[string]string{"code": "model_not_found", "message": "no such model"}})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(v map[string]any) {
		b, _ := json.Marshal(v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", v["type"], b)
	}
	send(map[string]any{"type": "response.created"})
	input, _ := body["input"].([]any)
	last := map[string]any{}
	if len(input) > 0 {
		last, _ = input[len(input)-1].(map[string]any)
	}
	tools, _ := body["tools"].([]any)
	if len(tools) > 0 && last["type"] != "function_call_output" {
		t, _ := tools[0].(map[string]any)
		name, _ := t["name"].(string)
		send(map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "function_call", "call_id": "call_1", "name": name, "arguments": ""}})
		send(map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "delta": `{"query":`})
		send(map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "delta": `"wombats"}`})
		send(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": map[string]any{"type": "function_call", "call_id": "call_1", "name": name, "arguments": `{"query":"wombats"}`}})
	} else {
		for _, p := range []string{"Hello ", "from the ", "plan."} {
			send(map[string]any{"type": "response.output_text.delta", "output_index": 0, "delta": p})
		}
	}
	send(map[string]any{"type": "response.completed", "response": map[string]any{"status": "completed",
		"usage": map[string]any{"input_tokens": 12, "output_tokens": 3, "input_tokens_details": map[string]any{"cached_tokens": 0}}}})
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
