package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/tools"
)

// The owner's answers that outlive one call: "always" for a kind of call in one place, and
// approvals that an unattended run left for later. Both live in one file on the runner, beside
// the session logs, where neither the shell nor the file tools can reach.

// accessGrant is an "always" answer: one part of a tools.Scope, in one place, valid at the
// level it was given at and any wider one.
type accessGrant struct {
	Place string     `json:"place"` // "chat", "project:<path>" or "terminal", with "host " before it on Host
	Part  string     `json:"part"`
	Mode  AccessMode `json:"mode"`
	Saved time.Time  `json:"saved"`
}

// waitingApproval is a step an unattended run skipped because it needed the owner.
type waitingApproval struct {
	Session SessionID   `json:"session"`
	Confirm ConfirmInfo `json:"confirm"`
	Scope   tools.Scope `json:"scope"`
	Created time.Time   `json:"created"`
}

type approvalFile struct {
	Grants  []accessGrant     `json:"grants,omitempty"`
	Waiting []waitingApproval `json:"waiting,omitempty"`
}

type approvalStore struct {
	mu   sync.Mutex
	path string
	data approvalFile
}

const maxWaiting = 50

func openApprovals(stateDir string) *approvalStore {
	st := &approvalStore{path: filepath.Join(stateDir, "sessions", ".approvals.json")}
	if b, err := os.ReadFile(st.path); err == nil {
		// A damaged file means no standing answers, never a wider one.
		if json.Unmarshal(b, &st.data) != nil {
			st.data = approvalFile{}
		}
	}
	return st
}

func (st *approvalStore) saveLocked() error {
	b, err := json.Marshal(st.data)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(st.path), ".approvals-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), st.path)
}

// allows reports whether every part is granted in place at mode.
func (st *approvalStore) allows(place string, mode AccessMode, parts []string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, p := range parts {
		if !slices.ContainsFunc(st.data.Grants, func(g accessGrant) bool {
			return g.Place == place && g.Part == p && mode.rank() >= g.Mode.rank()
		}) {
			return false
		}
	}
	return len(parts) > 0
}

func (st *approvalStore) grant(place string, mode AccessMode, parts []string, now time.Time) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, p := range parts {
		st.data.Grants = slices.DeleteFunc(st.data.Grants, func(g accessGrant) bool { return g.Place == place && g.Part == p })
		st.data.Grants = append(st.data.Grants, accessGrant{Place: place, Part: p, Mode: mode, Saved: now})
	}
	return st.saveLocked()
}

// drop forgets every standing answer in place, when the owner revokes access there.
func (st *approvalStore) drop(place string) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	n := len(st.data.Grants)
	st.data.Grants = slices.DeleteFunc(st.data.Grants, func(g accessGrant) bool { return g.Place == place })
	if len(st.data.Grants) == n {
		return nil
	}
	return st.saveLocked()
}

func (st *approvalStore) list(place string) []string {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []string
	for _, g := range st.data.Grants {
		if g.Place == place {
			out = append(out, g.Part)
		}
	}
	return out
}

func (st *approvalStore) wait(w waitingApproval) (ConfirmInfo, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, x := range st.data.Waiting {
		if x.Session == w.Session && x.Confirm.Location == w.Confirm.Location && slices.Equal(x.Scope.Parts, w.Scope.Parts) {
			return x.Confirm, false // the same step, skipped again by a later run
		}
	}
	st.data.Waiting = append(st.data.Waiting, w)
	if n := len(st.data.Waiting); n > maxWaiting {
		st.data.Waiting = st.data.Waiting[n-maxWaiting:]
	}
	_ = st.saveLocked()
	return w.Confirm, true
}

// waitsAt is where the call of a waiting approval was to run, "" when that makes no difference
// to it. old is the place of shell calls from before the choice existed.
func (st *approvalStore) waitsAt(id SessionID, confirm string, old Location) Location {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, w := range st.data.Waiting {
		if w.Session == id && w.Confirm.ID == confirm {
			if t := w.Confirm.Call.Tool; w.Confirm.Location == "" && (t == "shell" || t == "run") {
				return old
			}
			return w.Confirm.Location
		}
	}
	return ""
}

func (st *approvalStore) take(id SessionID, confirm string) (waitingApproval, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for i, w := range st.data.Waiting {
		if w.Session == id && w.Confirm.ID == confirm {
			st.data.Waiting = slices.Delete(st.data.Waiting, i, i+1)
			_ = st.saveLocked()
			return w, true
		}
	}
	return waitingApproval{}, false
}

func (st *approvalStore) waitingFor(id SessionID) []ConfirmInfo {
	st.mu.Lock()
	defer st.mu.Unlock()
	var out []ConfirmInfo
	for _, w := range st.data.Waiting {
		if w.Session == id {
			out = append(out, w.Confirm)
		}
	}
	return out
}

// placeLocked is where an "always" answer of this session applies.
func (s *session) placeLocked() string {
	at := ""
	if s.locationLocked() == OnHost && s.a.boxLocation(s.info.Mode) != OnHost {
		at = "host " // an answer for a container says nothing about the device itself
	}
	switch {
	case s.info.Mode == ModeChat:
		return at + "chat"
	case s.info.Project != "":
		return at + "project:" + s.info.Project
	}
	return at + "terminal"
}

// approvedLocked reports whether the owner already answered for scope, and uses up an answer
// given for one later call.
func (s *session) approvedLocked(t *task, mode AccessMode, scope tools.Scope) bool {
	if len(scope.Parts) == 0 {
		return false
	}
	missing := make([]string, 0, len(scope.Parts))
	for _, p := range scope.Parts {
		if !t.approvals[p] && s.approvedLater[p] == "" {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 && !s.a.approvals.allows(s.placeLocked(), mode, missing) {
		return false
	}
	for _, p := range scope.Parts {
		switch s.approvedLater[p] {
		case AnswerTask:
			t.approvals[p] = true
			delete(s.approvedLater, p)
		case AnswerOnce:
			delete(s.approvedLater, p)
		}
	}
	return true
}

// confirmLater answers an approval that an unattended run left behind. Allowing it tells the
// conversation to do the skipped step now, as the owner's own message.
func (a *Agent) confirmLater(ctx context.Context, s *session, confirmID string, ans Answer) error {
	s.mu.Lock()
	busy := s.task != nil && s.task.job != nil
	s.mu.Unlock()
	if busy && ans != AnswerDeny {
		return errScheduledTurn // the question stays
	}
	if ans != AnswerDeny {
		s.mu.Lock()
		now, old := s.ownLocationLocked(), a.boxLocation(s.info.Mode)
		s.mu.Unlock()
		if at := a.approvals.waitsAt(s.info.ID, confirmID, old); at != "" && at != now {
			// A yes for one place is no yes for the other.
			return fmt.Errorf("this step was for %s, and the chat now works in %s. Move the chat to %s first, or answer no", LocationLabels[at], LocationLabels[now], LocationLabels[at])
		}
	}
	w, ok := a.approvals.take(s.info.ID, confirmID)
	if !ok {
		return ErrNoConfirm
	}
	if w.Confirm.OnceOnly && ans != AnswerDeny {
		ans = AnswerOnce
	}
	s.mu.Lock()
	a.logEntry(s, entry{Type: entConfirmed, ConfirmID: confirmID, Answer: ans})
	s.emitLocked(Event{Type: EvConfirmed, Confirm: &ConfirmInfo{ID: confirmID}, Answer: ans})
	mode, place := s.modeLocked(), s.placeLocked()
	if ans == AnswerOnce || ans == AnswerTask {
		if s.approvedLater == nil {
			s.approvedLater = map[string]Answer{}
		}
		for _, p := range w.Scope.Parts {
			s.approvedLater[p] = ans
		}
	}
	s.mu.Unlock()
	if ans == AnswerDeny {
		return nil
	}
	if ans == AnswerAlways {
		if err := a.approvals.grant(place, mode, w.Scope.Parts, a.now()); err != nil {
			return fmt.Errorf("saving the approval: %w", err)
		}
	}
	err := a.Prompt(ctx, s.info.ID, fmt.Sprintf("I approve the step you had to skip while I was away: %s. Do it now, then report.\nThe call was %s %s", w.Scope.Label, w.Confirm.Call.Tool, w.Confirm.Call.Arguments))
	if err != nil { // the step did not start, so the question is open again
		a.approvals.wait(w)
		s.mu.Lock()
		for _, p := range w.Scope.Parts {
			delete(s.approvedLater, p)
		}
		a.logEntry(s, entry{Type: entConfirm, Confirm: &w.Confirm})
		s.emitLocked(Event{Type: EvConfirm, Confirm: &w.Confirm})
		s.mu.Unlock()
	}
	return err
}
