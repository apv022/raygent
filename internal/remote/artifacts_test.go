package remote

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
)

// artHost is a desktop core with its artifact store, as the app's core is.
type artHost struct {
	core.Core
	artifact.Local
}

func TestArtifactsComeFromTheDesktop(t *testing.T) {
	st, err := artifact.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fc := fakecore.New("desktop", fakecore.Options{Artifacts: st})
	c := hostClient(t, artHost{fc, artifact.Local{Store: st}})
	ctx := context.Background()
	info, err := c.Start(ctx, core.NewSession{Prompt: "make a wave simulator", Mode: core.ModeChat})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Wait(ctx, info.ID); err != nil {
		t.Fatal(err)
	}
	list, err := c.ArtifactList(ctx, string(info.ID))
	if err != nil || len(list) != 1 || list[0].Title != "Wave simulator" {
		t.Fatalf("list: %+v %v", list, err)
	}
	m, b, err := c.ArtifactContent(ctx, list[0].ID, 0)
	if err != nil || m.Rev != 1 || !strings.Contains(string(b), "<input") {
		t.Fatalf("content: %+v %d bytes %v", m, len(b), err)
	}
	if m, err = c.ArtifactSave(ctx, m.ID, []byte("<p>v2</p>"), 0, ""); err != nil || m.Rev != 2 {
		t.Fatalf("save: %+v %v", m, err)
	}
	if m, err = c.ArtifactRestore(ctx, m.ID, 1); err != nil || m.Rev != 3 {
		t.Fatalf("restore: %+v %v", m, err)
	}
	cp, err := c.ArtifactDuplicate(ctx, m.ID, 2)
	if err != nil || cp.Title != "Copy of Wave simulator" {
		t.Fatalf("duplicate: %+v %v", cp, err)
	}
	if _, b, _ := st.Content(cp.ID, 1); string(b) != "<p>v2</p>" {
		t.Fatalf("the copy on the desktop holds %q", b)
	}
	nm, err := c.ArtifactCreate(ctx, artifact.New{Session: string(info.ID), Owner: "desktop", Title: "Notes", Kind: artifact.Markdown, Content: []byte("# hi")})
	if err != nil || nm.Kind != artifact.Markdown {
		t.Fatalf("create: %+v %v", nm, err)
	}
	// The desktop's errors come back as the same errors.
	if _, _, err := c.ArtifactContent(ctx, "a-0000000000000000", 0); !errors.Is(err, artifact.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := c.ArtifactCreate(ctx, artifact.New{Session: string(info.ID), Kind: "exe", Content: []byte("x")}); !errors.Is(err, artifact.ErrBadKind) {
		t.Fatalf("bad kind: %v", err)
	}
}

func TestOlderDesktopSaysArtifactsAreUnavailable(t *testing.T) {
	c := hostClient(t, plainCore{fakecore.New("desktop", fakecore.Options{})})
	if _, err := c.ArtifactList(context.Background(), ""); !errors.Is(err, errNoArtifacts) {
		t.Fatalf("old host: %v", err)
	}
	var u artifact.Source = Unavailable{Name: "desktop", Cause: errors.New("offline")}
	if _, _, err := u.ArtifactContent(context.Background(), "a", 1); err == nil || !strings.Contains(err.Error(), "nothing runs on this device") {
		t.Fatalf("unavailable: %v", err)
	}
}

func TestArchiveOnTheDesktop(t *testing.T) {
	host := fakecore.New("desktop", fakecore.Options{})
	c := hostClient(t, host)
	ctx := context.Background()
	info, err := c.Start(ctx, core.NewSession{Prompt: "hi", Mode: core.ModeChat})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Archive(ctx, info.ID, true); err != nil {
		t.Fatal(err)
	}
	if s, _ := host.Session(ctx, info.ID); !s.Archived {
		t.Fatal("not archived on the desktop")
	}
	old := hostClient(t, plainCore{host})
	if err := old.Archive(ctx, info.ID, false); !errors.Is(err, errNoArchive) {
		t.Fatalf("old host: %v", err)
	}
}

func TestRemoteImageArtifactStreamAndRead(t *testing.T) {
	st, err := artifact.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fc := fakecore.New("desktop", fakecore.Options{Artifacts: st})
	c := hostClient(t, artHost{fc, artifact.Local{Store: st}})
	ctx := context.Background()
	info, err := c.Start(ctx, core.NewSession{Prompt: "Browser fixture: inline raster", Mode: core.ModeChat})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Wait(ctx, info.ID); err != nil {
		t.Fatal(err)
	}
	ch, err := c.Events(ctx, info.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for ev := range ch {
		if ev.Type == core.EvDone {
			break
		}
		if ev.Type != core.EvArtifact {
			continue
		}
		if ev.Artifact.Source != "https://example.test/inline-source" {
			t.Fatalf("source: %v", ev.Artifact)
		}
		m, content, err := c.ArtifactContent(ctx, ev.Artifact.ID, 1)
		if err != nil || m.Session != string(info.ID) || m.Kind != artifact.Image {
			t.Fatalf("remote attachment: %v %v", m, err)
		}
		raw, err := artifact.ImageBytes(content)
		if err != nil {
			t.Fatal(err)
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil || img.Bounds().Dx() != 3 {
			t.Fatalf("remote raster: %v", err)
		}
		return
	}
	t.Fatal("no remote image event")
}
