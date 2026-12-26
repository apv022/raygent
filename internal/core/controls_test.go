package core

import "testing"

func TestCutLogKeepsCharactersWhole(t *testing.T) {
	const text = "aé→z\n" // 1 + 2 + 3 + 1 + 1 bytes
	for _, c := range []struct {
		after int64
		max   int
		want  string
		next  int64
	}{{0, 100, text, 8}, {0, 2, "a", 1}, {1, 2, "é", 3}, {2, 100, "→z\n", 8}, {-2, 100, "z\n", 8}, {-4, 100, "z\n", 8}, {99, 5, "", 8}} {
		got := CutLog(text, c.after, c.max)
		if got.Text != c.want || got.Next != c.next || got.Size != 8 || got.From+int64(len(got.Text)) != got.Next {
			t.Errorf("CutLog(%d, %d) = %+v, want %q up to %d", c.after, c.max, got, c.want, c.next)
		}
	}
}
