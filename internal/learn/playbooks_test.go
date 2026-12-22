package learn

import "testing"

func TestPlaybookNamesStayReservedDuringLearning(t *testing.T) {
	l := &Learner{Dir: t.TempDir(), AutoApprove: true}
	for _, p := range playbooks {
		if err := l.sight(p.name, "replacement", "override", true); err == nil {
			t.Fatal(p.name)
		}
	}
	if skills, _ := l.List(); len(skills) != 0 {
		t.Fatal(skills)
	}
}
