package learn

import (
	"math"
	"strings"
	"unicode"
)

// Word scoring for memory and past chats: BM25 over light word stems, plain Go, no index file.

var stopWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`a an the and or but if then else of to in on at by for from with without about into over under
		is are was were be been being am do does did done have has had will would can could should shall may might must
		i me my mine we us our you your he him his she her they them their it its this that these those there here
		what which who whom whose when where why how not no yes so as than too very just also only please thanks thank
		ok okay hey hi hello want wants wanted need needs get got make made let lets like say said tell told ask asked
		know think thing things something anything one some any all more most much many now again still up out off
		owner user raygent remember im ive dont doesnt didnt cant wont its thats whats`) {
		m[w] = true
	}
	return m
}()

// stem cuts common English endings, so "servers" finds "server". Crude on purpose.
func stem(w string) string {
	for _, suffix := range []string{"ings", "ing", "ies", "ied", "ed", "es", "s"} {
		if s, ok := strings.CutSuffix(w, suffix); ok && len(s) >= 3 {
			switch suffix {
			case "ies", "ied":
				return s + "y"
			case "s":
				if strings.HasSuffix(s, "s") {
					return w
				}
			case "es", "ed":
				if !strings.HasSuffix(s, "s") && !strings.HasSuffix(s, "x") && !strings.HasSuffix(s, "h") {
					return strings.TrimSuffix(s, "e")
				}
			}
			return s
		}
	}
	return strings.TrimSuffix(w, "e")
}

// Terms are the content words of s, stemmed, in order, with repeats.
func Terms(s string) []string {
	s = strings.NewReplacer("'", "", "’", "").Replace(strings.ToLower(s))
	var out []string
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
		if stopWords[w] || len([]rune(w)) < 2 && w[0] < 0x80 && !unicode.IsNumber(rune(w[0])) {
			continue
		}
		out = append(out, stem(w))
	}
	return out
}

func termSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, t := range Terms(s) {
		m[t] = true
	}
	return m
}

// Similar reports whether two short texts are about the same thing: most content words of the
// shorter one are in the other. One shared word is enough only when that is all there is.
func Similar(a, b string) bool {
	x, y := termSet(a), termSet(b)
	if len(x) > len(y) {
		x, y = y, x
	}
	if len(x) == 0 {
		return false
	}
	hit := 0
	for t := range x {
		if y[t] {
			hit++
		}
	}
	if len(x) == 1 {
		return hit == 1 && len(y) <= 4
	}
	return float64(hit)/float64(len(x)) >= 0.6
}

// partial is how much a word counts when it only shares its start with the query's word
// ("homelab" for "home").
const partial = 0.5

func wordMatch(q, w string) float64 {
	if q == w {
		return 1
	}
	if len(q) >= 4 && len(w) >= 4 && (strings.HasPrefix(q, w) || strings.HasPrefix(w, q)) {
		return partial
	}
	return 0
}

// Match is one scored text.
type Match struct {
	Score float64
	Words int // how many different query words it holds
}

// Rank scores each document (as Terms) against the query's terms. Zero means no word matched.
func Rank(query []string, docs [][]string) []Match {
	out := make([]Match, len(docs))
	seen := map[string]bool{}
	total := 0
	for _, d := range docs {
		total += len(d)
	}
	if total == 0 {
		return out
	}
	avg := float64(total) / float64(len(docs))
	for _, q := range query {
		if seen[q] {
			continue
		}
		seen[q] = true
		tf := make([]float64, len(docs))
		df := 0.0
		for i, d := range docs {
			for _, w := range d {
				tf[i] += wordMatch(q, w)
			}
			if tf[i] > 0 {
				df++
			}
		}
		idf := math.Log(1 + (float64(len(docs))-df+0.5)/(df+0.5))
		for i, f := range tf {
			if f == 0 {
				continue
			}
			out[i].Words++
			out[i].Score += idf * f * 2.2 / (f + 1.2*(0.25+0.75*float64(len(docs[i]))/avg))
		}
	}
	return out
}
