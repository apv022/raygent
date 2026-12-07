package core

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// metrics records one line per finished task in agent/metrics/<date>.jsonl and
// keeps today's token total for the daily limit (spec section 4, Observability).
type metrics struct {
	dir string
	now func() time.Time

	mu    sync.Mutex
	day   string
	today int // tokens used today on this node
}

// taskRecord is one metrics line.
type taskRecord struct {
	Time       time.Time      `json:"time"`
	Session    SessionID      `json:"session"`
	Node       string         `json:"node"`
	Iterations int            `json:"iterations"`
	Tokens     int            `json:"tokens"`
	Input      int            `json:"input"`
	Cached     *int           `json:"cached,omitempty"`
	Output     int            `json:"output"`
	CostUSD    *float64       `json:"cost_usd,omitempty"`
	ToolCalls  int            `json:"tool_calls"`
	Denials    map[string]int `json:"denials,omitempty"`
	Confirms   map[string]int `json:"confirms,omitempty"`
	Millis     int64          `json:"millis"`
	Error      string         `json:"error,omitempty"`
}

func newMetrics(dir string, now func() time.Time) *metrics {
	m := &metrics{dir: dir, now: now}
	m.rollLocked()
	return m
}

// rollLocked starts a new day's total, reading today's file if it exists so a
// restart does not reset the daily limit.
func (m *metrics) rollLocked() {
	day := m.now().UTC().Format("2006-01-02")
	if day == m.day {
		return
	}
	m.day, m.today = day, 0
	f, err := os.Open(filepath.Join(m.dir, day+".jsonl"))
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var r taskRecord
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			m.today += r.Tokens
		}
	}
}

// addTokens counts tokens toward today's total as they are used.
func (m *metrics) addTokens(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rollLocked()
	m.today += n
}

// usedToday is today's token total.
func (m *metrics) usedToday() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rollLocked()
	return m.today
}

// record appends a finished task. Its tokens were already counted by addTokens.
func (m *metrics) record(r taskRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(m.dir, r.Time.UTC().Format("2006-01-02")+".jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		f.Close()
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
