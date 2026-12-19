package solapp

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/sol/sdk/go/sol"
)

// Artifacts: typed documents a session made, with immutable revisions (internal/artifact).
// The actions read and add revisions; the UI shows an HTML revision only through viewArtifact,
// whose response is its own sandbox: an opaque origin with no network, no app API and no
// navigation out. Nothing here runs a model or gives an artifact's content any power.

// artifactCSP isolates an HTML artifact. "sandbox allow-scripts" gives the document an opaque
// origin even when it is opened directly (no cookies, no storage, no same-origin reach into
// Raygent); default-src 'none' with connect-src 'none' keeps it off the network (inline script,
// style and data: images only); frame-ancestors 'self' lets only Raygent frame it.
const artifactCSP = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
	"img-src data: blob:; media-src data: blob:; font-src data:; connect-src 'none'; form-action 'none'; " +
	"base-uri 'none'; frame-src 'none'; worker-src 'none'; manifest-src 'none'; frame-ancestors 'self'"

// appCSP is added to every other response: the only frames Raygent's page may load are its
// own URLs (the artifact view), so a preview that tries to navigate its frame elsewhere is
// blocked by the page that embeds it.
const appCSP = "frame-src 'self'; object-src 'none'"

func (a *App) store() (artifact.Source, error) {
	if a.cfg.Artifacts == nil {
		return nil, sol.Errorf("not_implemented", "artifacts are not available here")
	}
	return a.cfg.Artifacts, nil
}

func artifactError(err error) error {
	switch {
	case errors.Is(err, artifact.ErrNotFound):
		return sol.Errorf("not_found", err.Error())
	case errors.Is(err, artifact.ErrTooLarge), errors.Is(err, artifact.ErrBadKind), errors.Is(err, artifact.ErrTooMany):
		return sol.Errorf("bad_request", err.Error())
	}
	return sol.Errorf("bad_request", err.Error())
}

func (a *App) actArtifacts(ctx context.Context, c sol.Call) (any, error) {
	st, err := a.store()
	if err != nil {
		return nil, err
	}
	var in struct{ Session string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	list, err := st.ArtifactList(ctx, in.Session)
	if err != nil {
		return nil, sol.Errorf("internal", err.Error())
	}
	return map[string]any{"artifacts": list}, nil
}

func (a *App) actArtifact(ctx context.Context, c sol.Call) (any, error) {
	st, err := a.store()
	if err != nil {
		return nil, err
	}
	var in struct {
		ID  string `json:"id"`
		Rev int    `json:"rev"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	m, b, err := st.ArtifactContent(ctx, in.ID, in.Rev)
	if err != nil {
		return nil, artifactError(err)
	}
	if m.Kind == artifact.Image {
		return nil, artifactError(artifact.ErrNotFound)
	}
	rev := in.Rev
	if rev == 0 {
		rev = m.Rev
	}
	return map[string]any{"artifact": m, "rev": rev, "content": string(b)}, nil
}

func (a *App) actArtifactSave(ctx context.Context, c sol.Call) (any, error) {
	st, err := a.store()
	if err != nil {
		return nil, err
	}
	var in struct {
		ID      string `json:"id"`
		Parent  int    `json:"parent"`
		Session string `json:"session"`
		Title   string `json:"title"`
		Kind    string `json:"kind"`
		Content string `json:"content"`
		Note    string `json:"note"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if in.ID == "" && in.Session == "" {
		return nil, sol.Errorf("bad_request", "give id (a new revision) or session (a new artifact)")
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "save an artifact revision"}, nil
	}
	var m artifact.Meta
	if in.ID != "" {
		m, err = st.ArtifactSave(ctx, in.ID, []byte(in.Content), in.Parent, in.Note)
	} else {
		info, serr := a.cfg.Core.Session(ctx, core.SessionID(in.Session))
		if serr != nil {
			return nil, apiError(serr)
		}
		m, err = st.ArtifactCreate(ctx, artifact.New{Session: string(info.ID), Owner: info.Owner, Title: in.Title, Kind: artifact.Kind(in.Kind), Content: []byte(in.Content)})
	}
	if err != nil {
		return nil, artifactError(err)
	}
	return map[string]any{"artifact": m}, nil
}

func (a *App) actArtifactRestore(ctx context.Context, c sol.Call) (any, error) {
	st, err := a.store()
	if err != nil {
		return nil, err
	}
	var in struct {
		ID  string `json:"id"`
		Rev int    `json:"rev"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "restore a revision as a new one"}, nil
	}
	m, err := st.ArtifactRestore(ctx, in.ID, in.Rev)
	if err != nil {
		return nil, artifactError(err)
	}
	return map[string]any{"artifact": m}, nil
}

func (a *App) actArtifactDuplicate(ctx context.Context, c sol.Call) (any, error) {
	st, err := a.store()
	if err != nil {
		return nil, err
	}
	var in struct {
		ID  string `json:"id"`
		Rev int    `json:"rev"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "copy an artifact into a new one"}, nil
	}
	m, err := st.ArtifactDuplicate(ctx, in.ID, in.Rev)
	if err != nil {
		return nil, artifactError(err)
	}
	return map[string]any{"artifact": m}, nil
}

// viewArtifact is GET /api/artifacts/{id}/{rev}/view: one saved HTML revision, as its own
// sandboxed document (artifactCSP). Markdown is rendered by the UI and is served here as
// plain text only.
func (a *App) viewArtifact(w http.ResponseWriter, r *http.Request) {
	st, err := a.store()
	if err != nil {
		sol.WriteError(w, err)
		return
	}
	rev, err := strconv.Atoi(r.PathValue("rev"))
	if err != nil || rev < 1 {
		sol.WriteError(w, sol.Errorf("bad_request", "bad revision"))
		return
	}
	m, b, err := st.ArtifactContent(r.Context(), r.PathValue("id"), rev)
	if err != nil {
		sol.WriteError(w, artifactError(err))
		return
	}
	if m.Kind == artifact.Image {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Security-Policy", artifactCSP)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), usb=(), serial=(), bluetooth=(), payment=(), clipboard-read=()")
	if m.Kind != artifact.HTML {
		h.Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write(b)
		return
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b)
	// The probe tells the UI that scripts run here. Where a host replaces this response's CSP
	// with one that forbids inline scripts (Sol's app proxy does today), no probe arrives and
	// the UI says the preview is static. It carries nothing and the UI acts on nothing else.
	_, _ = io.WriteString(w, liveProbe)
}

const liveProbe = "\n<script>try{parent.postMessage({raygentPreview:'live'},'*')}catch(e){}</script>\n"

// inlineImage serves only a normalized PNG from a live, authenticated session's
// own artifact set. It never fetches URLs and never serves text as an image.
func (a *App) inlineImage(w http.ResponseWriter, r *http.Request) {
	session := r.PathValue("session")
	if _, err := a.cfg.Core.Session(r.Context(), core.SessionID(session)); err != nil {
		http.NotFound(w, r)
		return
	}
	st, err := a.store()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	m, content, err := st.ArtifactContent(r.Context(), r.PathValue("id"), 1)
	if err != nil || m.Kind != artifact.Image || m.Session != session || m.Turn <= 0 {
		http.NotFound(w, r)
		return
	}
	b, err := artifact.ImageBytes(content)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	_, _ = w.Write(b)
}
