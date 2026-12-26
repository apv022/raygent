package solapp

import (
	"context"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/sol/sdk/go/sol"
)

// The owner's own changes in Memory & skills, and their answer to an offer. Only the owner on
// one of their devices may do these: another agent must not approve for them.

func ownerOnly(c sol.Call) error {
	if !c.Caller.Self || c.Caller.IsAgent() {
		return sol.ErrForbidden
	}
	return nil
}

func (a *App) actOffer(ctx context.Context, c sol.Call) (any, error) {
	if err := ownerOnly(c); err != nil {
		return nil, err
	}
	var in struct{ Session, Offer, Answer string }
	if err := c.Decode(&in); err != nil || in.Offer == "" || in.Answer != "accept" && in.Answer != "decline" {
		return nil, sol.Errorf("bad_request", "give a session, an offer and accept or decline")
	}
	id, err := sessionArg(in.Session)
	if err != nil {
		return nil, err
	}
	o, ok := a.cfg.Core.(core.OfferController)
	if !ok {
		return nil, sol.Errorf("not_implemented", "this runner has no suggestions yet (update Raygent there)")
	}
	if c.DryRun {
		return map[string]string{"offer": in.Offer, "answer": in.Answer}, nil
	}
	var out core.OfferInfo
	if in.Answer == "accept" {
		out, err = o.AcceptOffer(ctx, id, in.Offer)
	} else {
		out, err = o.DeclineOffer(ctx, id, in.Offer)
	}
	if err != nil {
		if err.Error() == core.ErrNoOffer.Error() {
			return nil, sol.Errorf("not_found", err.Error())
		}
		return nil, apiError(err)
	}
	return map[string]any{"offer": out}, nil
}

func (a *App) actSkillEdit(ctx context.Context, c sol.Call) (any, error) {
	if err := ownerOnly(c); err != nil {
		return nil, err
	}
	l, err := a.learning()
	if err != nil {
		return nil, err
	}
	var in struct{ Name, Revision, Text string }
	if err := c.Decode(&in); err != nil || in.Name == "" || in.Revision == "" || in.Text == "" {
		return nil, sol.Errorf("bad_request", "give the skill, the revision you read and its new text")
	}
	e, ok := l.(interface {
		EditSkill(context.Context, learn.SkillEdit) error
	})
	if !ok {
		return nil, sol.Errorf("not_implemented", "edit skills on the runner that keeps them")
	}
	if c.DryRun {
		return map[string]string{"name": in.Name}, nil
	}
	if err := e.EditSkill(ctx, learn.SkillEdit{Name: in.Name, Revision: in.Revision, Doc: in.Text}); err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return a.actLearned(ctx, c)
}

func (a *App) actSkillImport(ctx context.Context, c sol.Call) (any, error) {
	if err := ownerOnly(c); err != nil {
		return nil, err
	}
	l, err := a.learning()
	if err != nil {
		return nil, err
	}
	var in struct{ Path string }
	if err := c.Decode(&in); err != nil || in.Path == "" {
		return nil, sol.Errorf("bad_request", "give a skill folder inside SolDrive")
	}
	i, ok := l.(interface {
		ImportSkill(context.Context, string) (learn.Skill, error)
	})
	if !ok {
		return nil, sol.Errorf("not_implemented", "import skills on the runner that keeps them")
	}
	if c.DryRun {
		return map[string]string{"path": in.Path}, nil
	}
	s, err := i.ImportSkill(ctx, in.Path)
	if err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return map[string]any{"skill": s}, nil
}

func (a *App) actFact(ctx context.Context, c sol.Call) (any, error) {
	if err := ownerOnly(c); err != nil {
		return nil, err
	}
	l, err := a.learning()
	if err != nil {
		return nil, err
	}
	var in struct{ Op, Subject, Kind, Text, Old, Due string }
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	f, ok := l.(interface {
		ChangeFact(context.Context, string, learn.Note) (learn.Receipt, error)
	})
	if !ok {
		return nil, sol.Errorf("not_implemented", "change memory on the runner that keeps it")
	}
	if c.DryRun {
		return map[string]string{"op": in.Op, "subject": in.Subject}, nil
	}
	// What the owner typed here is their own statement.
	r, err := f.ChangeFact(ctx, in.Op, learn.Note{Subject: in.Subject, Kind: in.Kind, Text: in.Text, Old: in.Old, Due: in.Due,
		Quote: in.Text, Owner: []string{in.Text}, Source: "settings"})
	if err != nil {
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return map[string]any{"receipt": r}, nil
}
