package fakecore

import (
	"context"
	"strings"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/workspace"
)

var _ core.Workspaces = (*Core)(nil)

// demoDiffs are the scripted working folder's changes: synthetic, so `make dev` shows the
// Coder bar, the changes view and the handoff without touching a real repository.
var demoDiffs = []workspace.FileDiff{
	{Path: "store/cache.go", Status: "modified", Origin: workspace.OriginTask, Text: `diff --git a/store/cache.go b/store/cache.go
index 3b18e51..a1c0f2d 100644
--- a/store/cache.go
+++ b/store/cache.go
@@ -18,9 +18,13 @@ func (c *Cache) Get(key string) (Item, bool) {
 	c.mu.Lock()
 	defer c.mu.Unlock()
 	it, ok := c.items[key]
-	if !ok || it.expired(time.Now()) {
+	if !ok {
 		return Item{}, false
 	}
+	if it.expired(c.now()) {
+		delete(c.items, key)
+		return Item{}, false
+	}
 	return it, true
 }
`},
	{Path: "store/cache_test.go", Status: "untracked", Origin: workspace.OriginTask, Text: `diff --git a/store/cache_test.go b/store/cache_test.go
new file mode 100644
--- /dev/null
+++ b/store/cache_test.go
@@ -0,0 +1,9 @@
+package store
+
+func TestExpiredItemsAreDropped(t *testing.T) {
+	c := New(WithClock(fixed(10)))
+	c.Put("k", Item{Expires: 5})
+	if _, ok := c.Get("k"); ok {
+		t.Fatal("expired item returned")
+	}
+}
`},
	{Path: "NOTES.md", Status: "modified", Origin: workspace.OriginBefore, Text: `diff --git a/NOTES.md b/NOTES.md
index 9d1c2aa..5e07b31 100644
--- a/NOTES.md
+++ b/NOTES.md
@@ -1,3 +1,4 @@
 # Notes
 - build with ` + "`make build`" + `
 - tests: ` + "`go test ./...`" + `
+- TODO: ask about the cache TTL
`},
	{Path: "docs/logo.png", Status: "modified", Origin: workspace.OriginBefore, Binary: true},
}

func init() {
	for i := range demoDiffs {
		demoDiffs[i].Added, demoDiffs[i].Removed = 0, 0
		for _, l := range strings.Split(demoDiffs[i].Text, "\n") {
			switch {
			case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
			case strings.HasPrefix(l, "+"):
				demoDiffs[i].Added++
			case strings.HasPrefix(l, "-"):
				demoDiffs[i].Removed++
			}
		}
	}
}

// Workspace returns the scripted folder; a Coder session sees its demo changes.
func (c *Core) Workspace(_ context.Context, id core.SessionID) (workspace.Status, error) {
	st := workspace.Status{Dir: "~/code/demo-app", Repo: "~/code/demo-app", Branch: "main", Head: "4f2c1a9e0b7d"}
	if id != "" {
		c.mu.Lock()
		s, ok := c.sessions[id]
		var info core.SessionInfo
		if ok {
			info = s.info
		}
		c.mu.Unlock()
		if !ok {
			return st, core.ErrNoSession
		}
		if info.Mode == core.ModeChat {
			return st, core.ErrNoWorkspace
		}
		st.Since = &workspace.Since{Time: info.Created, Head: st.Head, Branch: st.Branch}
	}
	for _, d := range demoDiffs {
		if id == "" && d.Origin == workspace.OriginTask {
			continue
		}
		f := workspace.File{Path: d.Path, Status: d.Status}
		if id != "" {
			f.Origin = d.Origin
		}
		st.Files = append(st.Files, f)
	}
	return st, nil
}

// WorkspaceDiff returns a scripted diff.
func (c *Core) WorkspaceDiff(ctx context.Context, id core.SessionID, path string) (workspace.FileDiff, error) {
	st, err := c.Workspace(ctx, id)
	if err != nil {
		return workspace.FileDiff{}, err
	}
	for _, f := range st.Files {
		if f.Path == path {
			for _, d := range demoDiffs {
				if d.Path == path {
					d.Origin = f.Origin
					return d, nil
				}
			}
		}
	}
	return workspace.FileDiff{}, workspace.ErrNotChanged
}
