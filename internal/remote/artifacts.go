package remote

import (
	"context"
	"errors"
	"strings"

	"github.com/apv022/raygent/internal/artifact"
)

// Artifacts over the remote protocol: on a phone that runs its tasks on a desktop, the
// artifacts those tasks make are saved on the desktop, so the phone reads and adds revisions
// there. The host answers with its own artifact.Source (the app's core); the same owner-only
// check as every other request applies.

// errNoArtifacts is what a host without artifact support answers; a client also maps an older
// host's "unknown request" to it.
var errNoArtifacts = errors.New("the agent on that device can't show its artifacts yet (update Raygent there)")

// artReq carries an artifact request's arguments.
type artReq struct {
	Session string        `json:"session,omitempty"`
	ID      string        `json:"id,omitempty"`
	Rev     int           `json:"rev,omitempty"`
	Parent  int           `json:"parent,omitempty"`
	Title   string        `json:"title,omitempty"`
	Kind    artifact.Kind `json:"kind,omitempty"`
	Owner   string        `json:"owner,omitempty"`
	Turn    int64         `json:"turn,omitempty"`
	Content string        `json:"content,omitempty"`
	Note    string        `json:"note,omitempty"`
}

// artRes is an artifact answer.
type artRes struct {
	Meta    *artifact.Meta  `json:"meta,omitempty"`
	List    []artifact.Meta `json:"list,omitempty"`
	Content string          `json:"content,omitempty"`
}

func serveArtifact(ctx context.Context, src artifact.Source, m string, a artReq) (artRes, error) {
	var (
		meta artifact.Meta
		err  error
	)
	switch m {
	case "art_list":
		list, err := src.ArtifactList(ctx, a.Session)
		if list == nil {
			list = []artifact.Meta{}
		}
		return artRes{List: list}, err
	case "art_content":
		var b []byte
		meta, b, err = src.ArtifactContent(ctx, a.ID, a.Rev)
		if err != nil {
			return artRes{}, err
		}
		return artRes{Meta: &meta, Content: string(b)}, nil
	case "art_create":
		meta, err = src.ArtifactCreate(ctx, artifact.New{Session: a.Session, Turn: a.Turn, Owner: a.Owner, Title: a.Title, Kind: a.Kind, Content: []byte(a.Content)})
	case "art_save":
		meta, err = src.ArtifactSave(ctx, a.ID, []byte(a.Content), a.Parent, a.Note)
	case "art_restore":
		meta, err = src.ArtifactRestore(ctx, a.ID, a.Rev)
	case "art_duplicate":
		meta, err = src.ArtifactDuplicate(ctx, a.ID, a.Rev)
	default:
		return artRes{}, errNoArtifacts
	}
	if err != nil {
		return artRes{}, err
	}
	return artRes{Meta: &meta}, nil
}

// artErr turns the host's error text back into the artifact package's errors, so the UI shows
// "not found" and the size limits as it does for a local store.
func artErr(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	switch {
	case strings.HasPrefix(msg, "unknown request"), msg == errNoArtifacts.Error():
		return errNoArtifacts
	case msg == artifact.ErrNotFound.Error():
		return artifact.ErrNotFound
	case msg == artifact.ErrTooLarge.Error():
		return artifact.ErrTooLarge
	case msg == artifact.ErrBadKind.Error():
		return artifact.ErrBadKind
	case msg == artifact.ErrTooMany.Error():
		return artifact.ErrTooMany
	}
	return err
}

func (c *Client) art(ctx context.Context, m string, a artReq) (artRes, error) {
	var r artRes
	err := artErr(c.call(ctx, request{M: m, Art: &a}, &r))
	return r, err
}

func (c *Client) artMeta(ctx context.Context, m string, a artReq) (artifact.Meta, error) {
	r, err := c.art(ctx, m, a)
	if err != nil {
		return artifact.Meta{}, err
	}
	if r.Meta == nil {
		return artifact.Meta{}, errors.New("the other device sent no artifact")
	}
	return *r.Meta, nil
}

var _ artifact.Source = (*Client)(nil)

// ArtifactList lists the host's artifacts of a session.
func (c *Client) ArtifactList(ctx context.Context, session string) ([]artifact.Meta, error) {
	r, err := c.art(ctx, "art_list", artReq{Session: session})
	return r.List, err
}

// ArtifactContent reads one revision on the host.
func (c *Client) ArtifactContent(ctx context.Context, id string, rev int) (artifact.Meta, []byte, error) {
	r, err := c.art(ctx, "art_content", artReq{ID: id, Rev: rev})
	if err != nil {
		return artifact.Meta{}, nil, err
	}
	if r.Meta == nil {
		return artifact.Meta{}, nil, errors.New("the other device sent no artifact")
	}
	return *r.Meta, []byte(r.Content), nil
}

// ArtifactCreate makes an artifact on the host.
func (c *Client) ArtifactCreate(ctx context.Context, n artifact.New) (artifact.Meta, error) {
	return c.artMeta(ctx, "art_create", artReq{Session: n.Session, Turn: n.Turn, Owner: n.Owner, Title: n.Title, Kind: n.Kind, Content: string(n.Content)})
}

// ArtifactSave adds a revision on the host.
func (c *Client) ArtifactSave(ctx context.Context, id string, content []byte, parent int, note string) (artifact.Meta, error) {
	return c.artMeta(ctx, "art_save", artReq{ID: id, Content: string(content), Parent: parent, Note: note})
}

// ArtifactRestore restores a revision as a new one on the host.
func (c *Client) ArtifactRestore(ctx context.Context, id string, rev int) (artifact.Meta, error) {
	return c.artMeta(ctx, "art_restore", artReq{ID: id, Rev: rev})
}

// ArtifactDuplicate copies an artifact on the host.
func (c *Client) ArtifactDuplicate(ctx context.Context, id string, rev int) (artifact.Meta, error) {
	return c.artMeta(ctx, "art_duplicate", artReq{ID: id, Rev: rev})
}

var _ artifact.Source = Unavailable{}

func (u Unavailable) ArtifactList(context.Context, string) ([]artifact.Meta, error) {
	return nil, u.err()
}
func (u Unavailable) ArtifactContent(context.Context, string, int) (artifact.Meta, []byte, error) {
	return artifact.Meta{}, nil, u.err()
}
func (u Unavailable) ArtifactCreate(context.Context, artifact.New) (artifact.Meta, error) {
	return artifact.Meta{}, u.err()
}
func (u Unavailable) ArtifactSave(context.Context, string, []byte, int, string) (artifact.Meta, error) {
	return artifact.Meta{}, u.err()
}
func (u Unavailable) ArtifactRestore(context.Context, string, int) (artifact.Meta, error) {
	return artifact.Meta{}, u.err()
}
func (u Unavailable) ArtifactDuplicate(context.Context, string, int) (artifact.Meta, error) {
	return artifact.Meta{}, u.err()
}
