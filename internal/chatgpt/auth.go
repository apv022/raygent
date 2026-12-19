// Package chatgpt is the opt-in "Sign in with ChatGPT" provider: the official open-source
// token-sharing flow (https://developers.openai.com/siwc/token-sharing-open-source), so the
// owner's ChatGPT plan pays for Raygent's model calls through the Responses API.
//
//   - Sign-in is OAuth authorization code with PKCE (S256) over a loopback redirect
//     (http://127.0.0.1:<port>/auth/callback), with a fresh state, nonce and verifier per try.
//     Raygent ships no client id: the first sign-in uses client_id=dynamic_agent_client with
//     agent_name_hint and an opaque, stable ext_agent_host_id, and saves the issued client id.
//   - The ID token is verified (RS256 against the issuer's JWKS; iss, aud, exp, nonce), and
//     chatgpt.tokens.use.direct must have been granted before anything is saved or sent.
//   - Tokens stay in the trusted core: one 0600 file in the node-local config directory, never
//     in the synced brain, the shell's environment, logs, memory or skills. Refresh tokens
//     rotate; refreshes are serialized. Disconnect revokes the refresh token, then forgets.
//   - Nothing falls back: a refused scope, an expired or revoked sign-in, a plan limit or a
//     model the plan doesn't offer is an error that says so. No API key, no other model.
//   - Plan sign-in imports nothing: no ChatGPT memories or chats, and no Codex credentials.
package chatgpt

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Defaults of the official service. Tests point Issuer and API at a local mock.
const (
	DefaultIssuer = "https://auth.openai.com"
	DefaultAPI    = "https://api.openai.com/v1"
	// DefaultPort is the documented loopback port; only the port may vary between sign-ins.
	DefaultPort = 1455
	// ScopeDirect is the scope plan-funded inference needs.
	ScopeDirect = "chatgpt.tokens.use.direct"
	scopes      = "openid profile email offline_access resource.invoke " + ScopeDirect
	dynamicID   = "dynamic_agent_client"
	agentName   = "Raygent"
)

// Errors a caller can tell apart. None of them carries a token.
var (
	ErrNotSignedIn  = errors.New("not signed in with ChatGPT: sign in under Settings (or `raygent chatgpt login`)")
	ErrDenied       = errors.New("sign-in with ChatGPT was declined; nothing was saved")
	ErrScopeDenied  = errors.New("ChatGPT did not grant plan usage (" + ScopeDirect + "); nothing was saved and no model call was made")
	ErrSignInAgain  = errors.New("the ChatGPT sign-in expired or was revoked: sign in again. No other model or paid API was used")
	ErrBadIDToken   = errors.New("the ChatGPT ID token did not verify; nothing was saved")
	ErrStateInvalid = errors.New("the sign-in answer didn't match this sign-in (state); ignored")
)

// Creds are one signed-in account's tokens.
type Creds struct {
	ClientID     string    `json:"client_id"` // issued to this install; never dynamic_agent_client
	Account      string    `json:"account"`   // the ID token's sub
	Email        string    `json:"email,omitempty"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	IDToken      string    `json:"id_token,omitempty"`
	Expiry       time.Time `json:"expiry"`
	Scopes       []string  `json:"scopes"`
}

// Auth signs in, keeps the tokens fresh and signs out.
type Auth struct {
	Issuer string // default DefaultIssuer
	// Path is the credentials file (node-local config directory, mode 0600).
	Path string
	// HostID is the opaque, stable ext_agent_host_id of this install (a urn:uuid); it never
	// identifies the owner. Empty: made once and kept beside Path.
	HostID string
	HTTP   *http.Client
	Now    func() time.Time
	// OnSecret is told each token value, so the process's redactor can hide it.
	OnSecret func(string)

	mu    sync.Mutex // serializes refreshes and file writes
	creds *Creds
	disc  *discovery

	lastMu  sync.Mutex
	lastErr string    // the last plan refusal or lost sign-in, until a call succeeds
	lastAt  time.Time // when
}

// note keeps msg as the last plan or sign-in problem ("" clears it).
func (a *Auth) note(msg string) {
	a.lastMu.Lock()
	defer a.lastMu.Unlock()
	a.lastErr, a.lastAt = msg, a.now()
	if msg == "" {
		a.lastAt = time.Time{}
	}
}

type discovery struct {
	Authorize  string `json:"authorization_endpoint"`
	Token      string `json:"token_endpoint"`
	Revocation string `json:"revocation_endpoint"`
	JWKS       string `json:"jwks_uri"`
	Issuer     string `json:"issuer"`
}

func (a *Auth) issuer() string {
	if a.Issuer != "" {
		return strings.TrimRight(a.Issuer, "/")
	}
	return DefaultIssuer
}

func (a *Auth) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Auth) http() *http.Client {
	if a.HTTP != nil {
		return a.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: nil}}
}

// discover reads the issuer's OpenID configuration, with the documented endpoints as defaults.
func (a *Auth) discover(ctx context.Context) (*discovery, error) {
	if a.disc != nil {
		return a.disc, nil
	}
	iss := a.issuer()
	d := &discovery{Authorize: iss + "/api/accounts/authorize", Token: iss + "/api/accounts/oauth/token", Issuer: iss}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, iss+"/.well-known/openid-configuration", nil)
	resp, err := a.http().Do(req)
	if err != nil {
		return nil, fmt.Errorf("reaching %s: %w", req.URL.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s for its OpenID configuration", req.URL.Host, resp.Status)
	}
	var got discovery
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&got); err != nil {
		return nil, fmt.Errorf("OpenID configuration: %w", err)
	}
	if got.Revocation == "" || got.JWKS == "" {
		return nil, errors.New("the OpenID configuration has no revocation_endpoint or jwks_uri")
	}
	d.Revocation, d.JWKS = got.Revocation, got.JWKS
	if got.Issuer != "" {
		d.Issuer = got.Issuer
	}
	a.disc = d
	return d, nil
}

// ---- storage ----

// Load reads the saved credentials; ErrNotSignedIn when there are none.
func (a *Auth) Load() (*Creds, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.loadLocked()
}

func (a *Auth) loadLocked() (*Creds, error) {
	// Another local Raygent process may have logged out, changed
	// accounts or rotated the refresh token since our last request.
	b, err := os.ReadFile(a.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotSignedIn
	}
	if err != nil {
		return nil, err
	}
	var c Creds
	if err := json.Unmarshal(b, &c); err != nil || c.RefreshToken == "" || c.ClientID == "" {
		return nil, fmt.Errorf("%s is not a ChatGPT sign-in; sign in again", filepath.Base(a.Path))
	}
	a.secret(c)
	a.creds = &c
	return a.creds, nil
}

func (a *Auth) secret(c Creds) {
	if a.OnSecret == nil {
		return
	}
	for _, s := range []string{c.AccessToken, c.RefreshToken, c.IDToken} {
		if s != "" {
			a.OnSecret(s)
		}
	}
}

func (a *Auth) saveLocked(c *Creds) error {
	a.note("") // a new sign-in or a renewed one: an earlier "sign in again" is over
	if err := os.MkdirAll(filepath.Dir(a.Path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", " ")
	if err != nil {
		return err
	}
	tmp := a.Path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, a.Path); err != nil {
		return err
	}
	a.secret(*c)
	a.creds = c
	return nil
}

func (a *Auth) hostID() string {
	if a.HostID != "" {
		return a.HostID
	}
	p := filepath.Join(filepath.Dir(a.Path), "chatgpt-host-id")
	if b, err := os.ReadFile(p); err == nil && strings.HasPrefix(string(b), "urn:uuid:") {
		a.HostID = strings.TrimSpace(string(b))
		return a.HostID
	}
	u := make([]byte, 16)
	_, _ = rand.Read(u)
	u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
	h := hex.EncodeToString(u)
	a.HostID = fmt.Sprintf("urn:uuid:%s-%s-%s-%s-%s", h[:8], h[8:12], h[12:16], h[16:20], h[20:])
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	_ = os.WriteFile(p, []byte(a.HostID+"\n"), 0o600)
	return a.HostID
}

// ---- sign-in ----

// Login is one sign-in in progress: open URL in a browser, then Wait.
type Login struct {
	URL      string
	Redirect string
	done     chan result
	srv      *http.Server
}

type result struct {
	c   *Creds
	err error
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func random() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return b64(b)
}

// Begin starts the loopback listener (before any browser opens) and returns the URL to open.
// port 0 means DefaultPort; a negative port picks a free one (tests).
func (a *Auth) Begin(ctx context.Context, port int) (*Login, error) {
	d, err := a.discover(ctx)
	if err != nil {
		return nil, err
	}
	switch {
	case port == 0:
		port = DefaultPort
	case port < 0:
		port = 0
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, fmt.Errorf("the sign-in callback port: %w", err)
	}
	redirect := fmt.Sprintf("http://127.0.0.1:%d/auth/callback", ln.Addr().(*net.TCPAddr).Port)
	state, nonce, verifier := random(), random(), random()
	sum := sha256.Sum256([]byte(verifier))
	clientID := dynamicID
	if c, err := a.Load(); err == nil && c.ClientID != "" {
		clientID = c.ClientID
	}
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect},
		"scope": {scopes}, "resource": {DefaultAPI}, "state": {state}, "nonce": {nonce},
		"code_challenge": {b64(sum[:])}, "code_challenge_method": {"S256"},
	}
	if clientID == dynamicID {
		q.Set("agent_name_hint", agentName)
		q.Set("ext_agent_host_id", a.hostID())
	}
	l := &Login{URL: d.Authorize + "?" + q.Encode(), Redirect: redirect, done: make(chan result, 1)}
	mux := http.NewServeMux()
	var once sync.Once
	mux.HandleFunc("GET /auth/callback", func(w http.ResponseWriter, r *http.Request) {
		v := r.URL.Query()
		if v.Get("state") != state {
			http.Error(w, "This answer doesn't belong to the sign-in Raygent started.", http.StatusBadRequest)
			once.Do(func() { l.done <- result{err: ErrStateInvalid} })
			return
		}
		var res result
		switch {
		case v.Get("error") == "access_denied":
			res.err = ErrDenied
		case v.Get("error") != "":
			res.err = fmt.Errorf("sign-in with ChatGPT failed: %s", oneLine(v.Get("error")+" "+v.Get("error_description")))
		case v.Get("code") == "":
			res.err = errors.New("the sign-in answer has no code")
		default:
			issued := v.Get("client_id")
			if issued == "" || issued == dynamicID {
				issued = clientID
			}
			if issued == dynamicID {
				res.err = errors.New("ChatGPT did not issue a client id for Raygent; sign in again")
				break
			}
			res.c, res.err = a.exchange(r.Context(), d, issued, v.Get("code"), verifier, redirect, nonce)
		}
		if res.err != nil {
			fmt.Fprintf(w, "Raygent: %v\nYou can close this tab.\n", res.err)
		} else {
			fmt.Fprint(w, "Raygent is signed in with ChatGPT. You can close this tab.\n")
		}
		once.Do(func() { l.done <- res })
	})
	l.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = l.srv.Serve(ln) }()
	return l, nil
}

// Wait returns the signed-in account once the browser comes back (or ctx ends), and stops the
// listener.
func (l *Login) Wait(ctx context.Context) (*Creds, error) {
	defer func() {
		// The callback can report its result before net/http flushes the browser reply.
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := l.srv.Shutdown(ctx); err != nil {
			_ = l.srv.Close()
		}
	}()
	select {
	case r := <-l.done:
		return r.c, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type tokenAnswer struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	IDToken      string `json:"id_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
	Description  string `json:"error_description"`
}

func (a *Auth) postForm(ctx context.Context, endpoint string, form url.Values) (*tokenAnswer, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := a.http().Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("reaching %s: %v", req.URL.Host, errors.Unwrap(err))
	}
	defer resp.Body.Close()
	var t tokenAnswer
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&t)
	return &t, resp.StatusCode, nil
}

func (a *Auth) exchange(ctx context.Context, d *discovery, clientID, code, verifier, redirect, nonce string) (*Creds, error) {
	t, status, err := a.postForm(ctx, d.Token, url.Values{"grant_type": {"authorization_code"}, "client_id": {clientID},
		"code": {code}, "code_verifier": {verifier}, "redirect_uri": {redirect}, "resource": {DefaultAPI}})
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK || t.AccessToken == "" {
		if t.Error == "invalid_grant" {
			return nil, errors.New("the sign-in code was refused (invalid_grant); start the sign-in again")
		}
		return nil, fmt.Errorf("the token exchange failed: %s", oneLine(t.Error+" "+t.Description))
	}
	granted := strings.Fields(t.Scope)
	if !slices.Contains(granted, ScopeDirect) {
		return nil, ErrScopeDenied
	}
	claims, err := a.verifyID(ctx, d, t.IDToken, clientID, nonce)
	if err != nil {
		return nil, err
	}
	c := &Creds{ClientID: clientID, Account: claims.Sub, Email: claims.Email, AccessToken: t.AccessToken, RefreshToken: t.RefreshToken,
		IDToken: t.IDToken, Expiry: a.now().Add(time.Duration(t.ExpiresIn) * time.Second), Scopes: granted}
	if c.RefreshToken == "" {
		return nil, errors.New("ChatGPT gave no refresh token (offline_access); nothing was saved")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if old, err := a.loadLocked(); err == nil && old.Account != "" && old.Account != c.Account {
		// One credential record per issued client id and account: a different account replaces it.
		a.creds = nil
	}
	return c, a.saveLocked(c)
}

type idClaims struct {
	Iss   string `json:"iss"`
	Sub   string `json:"sub"`
	Aud   any    `json:"aud"`
	Exp   int64  `json:"exp"`
	Nonce string `json:"nonce"`
	Email string `json:"email"`
}

// verifyID checks an RS256 ID token against the issuer's JWKS and its claims.
func (a *Auth) verifyID(ctx context.Context, d *discovery, tok, clientID, nonce string) (*idClaims, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil, ErrBadIDToken
	}
	hb, err1 := base64.RawURLEncoding.DecodeString(parts[0])
	pb, err2 := base64.RawURLEncoding.DecodeString(parts[1])
	sig, err3 := base64.RawURLEncoding.DecodeString(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return nil, ErrBadIDToken
	}
	var h struct{ Alg, Kid string }
	if json.Unmarshal(hb, &h) != nil || h.Alg != "RS256" {
		return nil, fmt.Errorf("%w (alg %q)", ErrBadIDToken, h.Alg)
	}
	key, err := a.jwk(ctx, d, h.Kid)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) != nil {
		return nil, ErrBadIDToken
	}
	var c idClaims
	if json.Unmarshal(pb, &c) != nil {
		return nil, ErrBadIDToken
	}
	aud := false
	switch v := c.Aud.(type) {
	case string:
		aud = v == clientID
	case []any:
		for _, x := range v {
			aud = aud || x == clientID
		}
	}
	switch {
	case strings.TrimRight(c.Iss, "/") != strings.TrimRight(d.Issuer, "/"):
		return nil, fmt.Errorf("%w (issuer)", ErrBadIDToken)
	case !aud:
		return nil, fmt.Errorf("%w (audience)", ErrBadIDToken)
	case a.now().Unix() >= c.Exp:
		return nil, fmt.Errorf("%w (expired)", ErrBadIDToken)
	case c.Nonce != nonce:
		return nil, fmt.Errorf("%w (nonce)", ErrBadIDToken)
	case c.Sub == "":
		return nil, fmt.Errorf("%w (no sub)", ErrBadIDToken)
	}
	return &c, nil
}

func (a *Auth) jwk(ctx context.Context, d *discovery, kid string) (*rsa.PublicKey, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, d.JWKS, nil)
	resp, err := a.http().Do(req)
	if err != nil {
		return nil, fmt.Errorf("reaching the JWKS: %v", errors.Unwrap(err))
	}
	defer resp.Body.Close()
	var set struct {
		Keys []struct{ Kty, Kid, N, E string } `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&set); err != nil {
		return nil, fmt.Errorf("JWKS: %w", err)
	}
	for _, k := range set.Keys {
		if k.Kty != "RSA" || (kid != "" && k.Kid != kid) {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil {
			continue
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}, nil
	}
	return nil, fmt.Errorf("%w (no key %q in the JWKS)", ErrBadIDToken, kid)
}

// ---- tokens in use ----

// unusable are the refresh errors that mean "sign in again".
var unusable = []string{"invalid_grant", "invalid_refresh_token", "token_expired", "refresh_token_expired", "refresh_token_invalidated", "refresh_token_reused"}

// Token returns a usable access token, refreshing it first when it is (nearly) expired.
func (a *Auth) Token(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, err := a.loadLocked()
	if err != nil {
		return "", err
	}
	if !slices.Contains(c.Scopes, ScopeDirect) {
		return "", ErrScopeDenied
	}
	if a.now().Add(60 * time.Second).Before(c.Expiry) {
		return c.AccessToken, nil
	}
	if err := a.refreshLocked(ctx, c); err != nil {
		return "", err
	}
	return a.creds.AccessToken, nil
}

// Refresh renews the tokens now (after the API refused the access token).
func (a *Auth) Refresh(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, err := a.loadLocked()
	if err != nil {
		return "", err
	}
	if err := a.refreshLocked(ctx, c); err != nil {
		return "", err
	}
	return a.creds.AccessToken, nil
}

func (a *Auth) refreshLocked(ctx context.Context, c *Creds) error {
	d, err := a.discover(ctx)
	if err != nil {
		return err
	}
	t, status, err := a.postForm(ctx, d.Token, url.Values{"grant_type": {"refresh_token"}, "client_id": {c.ClientID},
		"refresh_token": {c.RefreshToken}, "resource": {DefaultAPI}})
	if err != nil {
		return err
	}
	if status != http.StatusOK || t.AccessToken == "" {
		if slices.Contains(unusable, t.Error) || status == http.StatusUnauthorized {
			return ErrSignInAgain
		}
		if t.Error == "invalid_client" {
			return errors.New("ChatGPT no longer knows Raygent's client id (invalid_client): disconnect and sign in again")
		}
		return fmt.Errorf("refreshing the ChatGPT sign-in failed: %s", oneLine(t.Error+" "+t.Description))
	}
	n := *c
	n.AccessToken = t.AccessToken
	if t.RefreshToken != "" {
		n.RefreshToken = t.RefreshToken // rotated: replace together
	}
	if t.IDToken != "" {
		n.IDToken = t.IDToken
	}
	if t.Scope != "" {
		n.Scopes = strings.Fields(t.Scope)
	}
	n.Expiry = a.now().Add(time.Duration(t.ExpiresIn) * time.Second)
	if err := a.saveLocked(&n); err != nil {
		return err
	}
	if !slices.Contains(n.Scopes, ScopeDirect) {
		return ErrScopeDenied
	}
	return nil
}

// Disconnect revokes the refresh token and forgets the sign-in. A revocation that can't be
// confirmed still forgets it here, and says so.
func (a *Auth) Disconnect(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, err := a.loadLocked()
	if errors.Is(err, ErrNotSignedIn) {
		return nil
	}
	var revokeErr error
	if err == nil {
		revokeErr = errors.New("could not reach ChatGPT to revoke the sign-in")
		if d, derr := a.discover(ctx); derr == nil {
			for try := 0; try < 3; try++ {
				_, status, perr := a.postForm(ctx, d.Revocation, url.Values{"token": {c.RefreshToken}, "token_type_hint": {"refresh_token"}, "client_id": {c.ClientID}})
				if perr == nil && status == http.StatusOK {
					revokeErr = nil
					break
				}
				if perr == nil && status < 500 {
					revokeErr = fmt.Errorf("ChatGPT answered %d to the revocation", status)
					break
				}
				select {
				case <-ctx.Done():
					try = 3
				case <-time.After(time.Duration(200*(try+1)) * time.Millisecond):
				}
			}
		}
	}
	a.creds = nil
	a.note("")
	if rerr := os.Remove(a.Path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
		return rerr
	}
	if revokeErr != nil {
		return fmt.Errorf("signed out here, but %v: disconnect Raygent in ChatGPT Settings too", revokeErr)
	}
	return nil
}

// Status says who is signed in, without any token.
type Status struct {
	SignedIn bool      `json:"signed_in"`
	Account  string    `json:"account,omitempty"`
	Email    string    `json:"email,omitempty"`
	Expiry   time.Time `json:"expiry,omitzero"`
	Plan     bool      `json:"plan_usage"` // chatgpt.tokens.use.direct granted
	// LastError is the last plan refusal (a usage limit, say) or lost sign-in, until a call
	// succeeds; LastErrorAt is when it happened.
	LastError   string    `json:"last_error,omitempty"`
	LastErrorAt time.Time `json:"last_error_at,omitzero"`
}

// Status reports the sign-in.
func (a *Auth) Status() Status {
	a.lastMu.Lock()
	last, at := a.lastErr, a.lastAt
	a.lastMu.Unlock()
	c, err := a.Load()
	if err != nil {
		return Status{LastError: last, LastErrorAt: at}
	}
	return Status{SignedIn: true, Account: c.Account, Email: c.Email, Expiry: c.Expiry, Plan: slices.Contains(c.Scopes, ScopeDirect),
		LastError: last, LastErrorAt: at}
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
