package core

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/tools"
)

// Artifacts the model writes in its reply (TASKS.md, "typed artifact creation"). The model
// gets no tool for this: it writes a fenced block in a typed format and the core, after the
// reply is complete, saves each block as an artifact of the session's turn. Nothing runs and
// nothing outside the session's own artifacts changes, so Chat sessions can use it too.
//
//	```artifact html Wave simulator
//	<!doctype html>…
//	```
//
// The opening fence may be longer than three backticks (or tildes) so the content can hold
// shorter fences; the block ends at a line of only the same character, at least as long.
// Writing a block with the title of an artifact the session already has adds a revision.

// artifactRules is the prompt text that offers the format. Only sessions that start with it
// (SessionInfo.Artifacts) have their replies parsed, so sessions from before keep exactly
// the behaviour their log recorded.
const artifactRules = "- For a self-contained page (an interactive demo, a visual, a small tool) or a long document the owner will want to keep, write it as an artifact: a fenced block whose opening line is ```artifact html <title> or ```artifact markdown <title>, holding the whole page or document. An HTML artifact is one self-contained file: inline CSS and JavaScript, no external scripts, fonts, images or requests (it runs in a sandbox with no network). Use a longer fence (````) when the content holds ```. To change an artifact, write it again in full with the same title; that saves a new version and keeps the old ones. Keep the rest of the reply short: the artifact opens beside the chat.\n"

var artifactOpen = regexp.MustCompile("^(`{3,}|~{3,})[ \t]*artifact[ \t]+(html|markdown|md)(?:[ \t]+(.*))?$")

// artifactBlock is one block found in a reply.
type artifactBlock struct {
	Kind    artifact.Kind
	Title   string
	Content string
	start   int // byte offsets of the whole block in the reply
	end     int
}

// parseArtifacts finds the complete artifact blocks in text, in order. A block with no closing
// fence (a reply cut off at the token limit) is left alone.
func parseArtifacts(text string) []artifactBlock {
	var out []artifactBlock
	lines := strings.SplitAfter(text, "\n")
	off := 0
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r\n")
		m := artifactOpen.FindStringSubmatch(strings.TrimRight(line, " \t"))
		if m == nil {
			off += len(lines[i])
			continue
		}
		fence, start := m[1], off
		body := off + len(lines[i])
		closed := false
		pos := body
		for j := i + 1; j < len(lines); j++ {
			l := strings.TrimSpace(lines[j])
			if len(l) >= len(fence) && strings.Trim(l, fence[:1]) == "" {
				b := artifactBlock{Kind: artifact.Markdown, Title: cleanArtifactTitle(m[3]), start: start, end: pos + len(lines[j])}
				if m[2] == "html" {
					b.Kind = artifact.HTML
				}
				b.Content = strings.TrimRight(text[body:pos], "\r\n")
				out = append(out, b)
				off = b.end
				i, closed = j, true
				break
			}
			pos += len(lines[j])
		}
		if !closed {
			break
		}
	}
	return out
}

func cleanArtifactTitle(t string) string {
	t = strings.TrimSpace(t)
	if len(t) >= 2 && (t[0] == '"' && t[len(t)-1] == '"' || t[0] == '\'' && t[len(t)-1] == '\'') {
		t = t[1 : len(t)-1]
	}
	if t = strings.TrimSpace(t); t == "" {
		t = "Untitled"
	}
	return t
}

// saveArtifacts saves the artifact blocks of a finished reply and returns the reply as the
// owner reads it: each saved block becomes a one-line mention, a block that could not be
// saved stays and gets a note. The history keeps the reply as the model wrote it, so it can
// revise its own artifacts.
func (a *Agent) saveArtifacts(s *session, reply string) string {
	s.mu.Lock()
	on, turn, id := s.info.Artifacts, s.lastUser, string(s.info.ID)
	s.mu.Unlock()
	if !on || a.arts == nil {
		return reply
	}
	blocks := parseArtifacts(reply)
	if len(blocks) == 0 {
		return reply
	}
	existing, _ := a.arts.List(id)
	var b strings.Builder
	last := 0
	for _, blk := range blocks {
		b.WriteString(reply[last:blk.start])
		last = blk.end
		content := []byte(a.red.String(blk.Content))
		title := a.red.String(blk.Title)
		var (
			m   artifact.Meta
			err error
		)
		if prev, ok := findArtifact(existing, title, blk.Kind); ok {
			m, err = a.arts.Save(prev.ID, content, prev.Rev, "edited by Raygent")
		} else {
			m, err = a.arts.Create(artifact.New{Session: id, Turn: turn, Owner: a.node, Title: title, Kind: blk.Kind, Content: content})
			if err == nil {
				existing = append(existing, m)
			}
		}
		if err != nil {
			a.log.Warn("artifact not saved", "session", id, "err", err)
			note := fmt.Sprintf("\n\n_The artifact “%s” wasn't saved: %s._\n", title, err)
			b.WriteString(reply[blk.start:blk.end])
			b.WriteString(note)
			s.emit(Event{Type: EvText, Text: a.red.String(note)}) // the UI folds the block away
			continue
		}
		for i := range existing {
			if existing[i].ID == m.ID {
				existing[i] = m
			}
		}
		ref := &ArtifactRef{ID: m.ID, Rev: m.Rev, Title: m.Title, Kind: string(m.Kind)}
		s.mu.Lock()
		a.logEntry(s, entry{Type: entArtifact, Artifact: ref})
		s.emitLocked(Event{Type: EvArtifact, Artifact: ref})
		s.mu.Unlock()
		if m.Rev > 1 {
			fmt.Fprintf(&b, "_Artifact: %s (version %d)_\n", m.Title, m.Rev)
		} else {
			fmt.Fprintf(&b, "_Artifact: %s_\n", m.Title)
		}
	}
	b.WriteString(reply[last:])
	return strings.TrimSpace(b.String())
}

// findArtifact is the session's artifact with this title and kind (the latest if several).
func findArtifact(list []artifact.Meta, title string, k artifact.Kind) (artifact.Meta, bool) {
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].Kind == k && strings.EqualFold(list[i].Title, title) {
			return list[i], true
		}
	}
	return artifact.Meta{}, false
}

func (a *Agent) saveInlineImage(s *session, t *task, img tools.FetchedImage) error {
	if a.arts == nil {
		return fmt.Errorf("media storage unavailable")
	}
	s.mu.Lock()
	if t.images >= 2 {
		s.mu.Unlock()
		return fmt.Errorf("each turn can attach at most two previews")
	}
	t.images++
	id, turn := string(s.info.ID), s.lastUser
	s.mu.Unlock()
	title := a.red.String(img.Alt)
	if strings.TrimSpace(title) == "" {
		title = "Web image"
	}
	m, err := a.arts.CreateImage(id, turn, a.node, title, img.Raster)
	if err != nil {
		return err
	}
	ref := &ArtifactRef{ID: m.ID, Rev: 1, Title: m.Title, Kind: string(artifact.Image), Source: a.red.String(img.Source)}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := a.writeEntry(s, entry{Type: entArtifact, Artifact: ref}); err != nil {
		return err
	}
	s.emitLocked(Event{Type: EvArtifact, Artifact: ref})
	return nil
}
