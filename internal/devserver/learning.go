package devserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/redact"
)

// devLearning is the real learner over a temporary folder of made-up memory and skills, so the
// Memory & skills page is worked with as on a runner. No model learns here.
type devLearning struct{ l *learn.Learner }

var devBrain = map[string]string{
	"memory/preferences.md": "# preferences\n\n- Prefers metric units and short answers [stated 2026-12-02 lab-1]\n- Wants tests run before a change is called done [stated 2026-12-11]\n",
	"memory/people.md":      "# people\n\n- Sam looks after the shared photo folder [stated 2026-12-14]\n",
	"memory/demo-app.md":    "# demo-app\n\n- Deploys with make deploy to web1 [inferred 2026-12-18]\n- Uses Go 1.25 and plain JavaScript, no build step [stated 2026-12-18]\n",
	"memory/commitments.md": "# commitments\n\n- [ ] Renew the library card due 2027-01-09 [stated 2026-12-20]\n- [x] Send the ski list to Sam [stated 2026-12-12]\n",
	"skills/check-records.md": "---\nname: check-records\ndescription: Check a folder of JSON records in counted batches\n---\n" +
		"1. Count the records.\n2. Run check.py over 25 at a time and save each result.\n3. Recheck what was repaired, then write the report.\n",
	"skills-pending/tidy-screenshots.md": "---\nname: tidy-screenshots\ndescription: File screenshots by month\n---\n1. List the folder.\n2. Move each picture to a folder named after its month.\n",
}

func newLearning(dir string, seed bool) (*devLearning, error) {
	d := &devLearning{&learn.Learner{Dir: dir, Redactor: redact.New()}}
	if err := os.MkdirAll(dir, 0o700); err != nil || !seed {
		return d, err
	}
	for name, text := range devBrain {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			return nil, err
		}
	}
	return d, nil
}

func (d *devLearning) List() ([]learn.Skill, []learn.Memory) { return d.l.List() }
func (d *devLearning) Act(name, action string, revision ...string) error {
	return d.l.Act(name, action, revision...)
}
func (d *devLearning) Forget(name string) error { return d.l.Forget(name) }
func (d *devLearning) Draft(context.Context, core.SessionID) (string, error) {
	return "", errors.New("the demo has no model to draft with")
}

func (d *devLearning) EditSkill(ctx context.Context, e learn.SkillEdit) error {
	_, err := d.l.EditSkill(ctx, e)
	return err
}

func (d *devLearning) ChangeFact(ctx context.Context, op string, n learn.Note) (learn.Receipt, error) {
	switch op {
	case "remember", "correct":
		return d.l.Remember(ctx, n)
	case "forget":
		return d.l.ForgetFact(ctx, n.Subject, n.Old)
	case "done":
		return d.l.CloseFact(ctx, n.Old)
	}
	return learn.Receipt{}, errors.New("unknown change")
}
