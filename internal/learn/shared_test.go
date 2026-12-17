package learn

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/apv022/raygent/internal/redact"
)

func TestTwoClientsRecallCorrectAndRejectSecrets(t *testing.T) {
	first := learner(t, `{"memories":[{"file":"sky","text":"Sky uses port 7443."},{"file":"login","text":"password=discard"},{"file":"credential","text":"raw-opaque-key"}]}`)
	first.Redactor = redact.New("raw-opaque-key")
	first.AfterTask(t.Context(), "Record the Sky deployment.", false, false)
	second := learner(t, `{"memories":[{"file":"sky","text":"Sky uses port 8443.","replaces":"Sky uses port 7443."}]}`)
	second.Dir = first.Dir
	if s := second.Index().Summary(); !strings.Contains(s, "7443") || strings.Contains(s, "discard") || strings.Contains(s, "raw-opaque-key") {
		t.Fatal("bad initial memory")
	}
	second.AfterTask(t.Context(), "Correct the service port.", false, false)
	if s := first.Index().Summary(); strings.Contains(s, "7443") || !strings.Contains(s, "8443") {
		t.Fatal(s)
	}
	if first.remember("sky", "stale", "Sky uses port 7443.") == nil {
		t.Fatal("stale correction accepted")
	}
	for _, secret := range []string{"SSH_AUTH_SOCK=/tmp/foo", "-----BEGIN OPENSSH PRIVATE KEY-----", "Bearer abc", "token=opaque", "https://me:password@host/"} {
		if first.remember("sky", secret, "") == nil || first.sight("setup", "task", secret, true) == nil {
			t.Fatal("accepted private material")
		}
	}
}
func TestCompetingLearners(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Go(func() {
			if e := (&Learner{Dir: dir}).remember("project", fmt.Sprintf("service-%02d", i), ""); e != nil {
				t.Error(e)
			}
		})
	}
	wg.Wait()
	if strings.Count((&Learner{Dir: dir}).Index().Summary(), "service-") != 12 {
		t.Fatal("lost concurrent fact")
	}
}
