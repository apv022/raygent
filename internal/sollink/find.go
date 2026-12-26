package sollink

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"unicode"

	"github.com/apv022/sol/sdk/go/sol"
)

// stopWords say nothing about which action is meant.
var stopWords = map[string]bool{"a": true, "an": true, "the": true, "my": true, "me": true, "i": true, "to": true, "of": true, "for": true,
	"in": true, "on": true, "and": true, "or": true, "with": true, "is": true, "are": true, "all": true, "what": true, "which": true, "do": true,
	"can": true, "you": true, "please": true, "from": true, "at": true, "it": true, "that": true, "this": true, "app": true, "apps": true, "sol": true}

// sameWords are everyday words for the same thing, each group once.
var sameWords = [][]string{
	{"add", "create", "new", "make"}, {"delete", "remove", "trash", "erase"}, {"find", "search", "look"}, {"list", "show", "view", "browse", "see"},
	{"update", "edit", "change", "modify"}, {"task", "todo", "reminder", "remind", "checklist"}, {"event", "appointment", "meeting", "schedule", "agenda"},
	{"photo", "picture", "image"}, {"repo", "repository", "git", "code"}, {"file", "document", "folder", "drive"}, {"note", "memo"},
	{"book", "library", "text", "read"}, {"video", "clip", "movie"}, {"money", "coin", "wallet", "balance", "pay"}, {"contact", "person", "people", "friend"},
	{"device", "computer", "phone", "laptop", "machine"},
}

var synonyms = func() map[string]int {
	m := map[string]int{}
	for i, g := range sameWords {
		for _, w := range g {
			m[stem(w)] = i + 1
		}
	}
	return m
}()

func stem(w string) string {
	for _, end := range []string{"ies", "ing", "es", "ed", "s"} {
		if r, ok := strings.CutSuffix(w, end); ok && len(r) >= 3 {
			if end == "ies" {
				return r + "y"
			}
			return r
		}
	}
	return w
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// QueryWords are the words of a query that say something; all of them when none does.
func QueryWords(q string) []string {
	var out []string
	all := words(q)
	for _, w := range all {
		if !stopWords[w] {
			out = append(out, w)
		}
	}
	if len(out) == 0 {
		return all
	}
	return out
}

// Field is text to match, worth Weight for an exact word.
type Field struct {
	Text   string
	Weight int
}

// Score says how well fields match the query words: every word counts by its best match, so a
// long question finds something and more matching words rank higher. 0 is no match.
func Score(query []string, fields ...Field) int {
	total, hit := 0, 0
	for _, q := range query {
		best, qs := 0, stem(q)
		for _, f := range fields {
			for _, w := range words(f.Text) {
				ws, n := stem(w), 0
				switch {
				case w == q:
					n = 4
				case ws == qs:
					n = 3
				case len(qs) >= 3 && (strings.HasPrefix(ws, qs) || len(ws) >= 3 && strings.HasPrefix(qs, ws)):
					n = 2
				case synonyms[qs] != 0 && synonyms[qs] == synonyms[ws]:
					n = 2
				}
				best = max(best, n*f.Weight)
			}
		}
		if best > 0 {
			hit++
			total += best
		}
	}
	if hit == 0 {
		return 0
	}
	return total + 8*hit*hit/len(query)
}

// Hit is a found action.
type Hit struct {
	Spec  sol.ActionSpec
	Score int
}

// Rank orders actions by how well they match query and drops the ones that hardly do.
func Rank(cat []sol.ActionSpec, apps []EnvApp, query string) []Hit {
	q := QueryWords(query)
	about := map[string]string{}
	for _, a := range apps {
		about[a.ID] = a.Name + " " + a.Description
	}
	var out []Hit
	best := 0
	for _, a := range cat {
		app, verb, _ := strings.Cut(a.Name, ".")
		var in []string
		if a.Input != nil {
			for p := range a.Input.Properties {
				in = append(in, p)
			}
		}
		if n := Score(q, Field{app, 4}, Field{verb, 4}, Field{a.Description, 2}, Field{about[app], 1}, Field{strings.Join(in, " "), 1}); n > 0 {
			out = append(out, Hit{Spec: a, Score: n})
			best = max(best, n)
		}
	}
	keep := out[:0]
	for _, h := range out {
		if h.Score*3 >= best {
			keep = append(keep, h)
		}
	}
	sort.SliceStable(keep, func(i, j int) bool {
		if keep[i].Score != keep[j].Score {
			return keep[i].Score > keep[j].Score
		}
		return keep[i].Spec.Name < keep[j].Spec.Name
	})
	return keep
}

// Search returns the actions that match query, best first: all of one app when query is just
// its name, every action when it is empty. limit 0 means no limit.
func (l *Link) Search(ctx context.Context, query string, limit int) ([]ActionInfo, error) {
	cat, err := l.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var specs []sol.ActionSpec
	for _, a := range cat {
		if q == "" || AppOf(a.Name) == q {
			specs = append(specs, a)
		}
	}
	if len(specs) == 0 {
		for _, h := range Rank(cat, nil, query) {
			specs = append(specs, h.Spec)
		}
	}
	if limit > 0 && len(specs) > limit {
		specs = specs[:limit]
	}
	out := make([]ActionInfo, 0, len(specs))
	for _, a := range specs {
		out = append(out, InfoOf(a))
	}
	return out, nil
}

// InfoOf is an action as the model sees it.
func InfoOf(a sol.ActionSpec) ActionInfo {
	in, _ := json.Marshal(a.Input)
	return ActionInfo{Name: a.Name, Description: a.Description, Effect: a.Effect, Approval: a.Approval, OutputSecret: a.OutputSecret, Input: in}
}

// Folders finds folders in the owner's SolDrive by name, through the Files app.
func (l *Link) Folders(ctx context.Context, query string, limit int) []string {
	if _, ok, err := l.Spec(ctx, "files.search"); err != nil || !ok {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, w := range QueryWords(query) {
		if len(w) < 3 || len(out) >= limit {
			continue
		}
		res, err := l.Call(ctx, "files.search", mustJSON(map[string]any{"query": w, "limit": 60}), "", 0)
		if err != nil {
			return out
		}
		var rows []fileInfo
		if json.Unmarshal(unwrap(res), &rows) != nil {
			return out
		}
		for _, r := range rows {
			if r.Type == "dir" && !seen[r.Path] && len(out) < limit {
				seen[r.Path] = true
				out = append(out, r.Path)
			}
		}
	}
	return out
}
