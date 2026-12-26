package proc

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"sync"
	"time"
)

// Scripted is a box for tests that must not run anything: Run answers each command. Its ctx
// ends when the command is stopped.
type Scripted struct {
	Name string
	Run  func(ctx context.Context, command string, readOnly bool) (output string, code int)
}

func (s *Scripted) Key() string      { return "scripted:" + s.Name }
func (s *Scripted) Env() []string    { return nil }
func (s *Scripted) User() (int, int) { return 0, 0 }

func (s *Scripted) Connect(context.Context, bool) (io.ReadWriteCloser, error) {
	a, b := net.Pipe()
	go s.serve(newConn(b))
	return a, nil
}

func (s *Scripted) serve(c *conn) {
	var mu sync.Mutex
	stops := map[string]context.CancelFunc{}
	for {
		_, b, err := c.read()
		var q request
		if err != nil || json.Unmarshal(b, &q) != nil {
			return
		}
		r := reply{ID: q.ID}
		switch q.Op {
		case "hello":
			r.Proto = protoVersion
		case "signal":
			mu.Lock()
			if stop := stops[q.Proc]; stop != nil {
				stop()
			}
			mu.Unlock()
		case "file":
			r.Error = "no files here"
		case "start":
			ctx, stop := context.WithCancel(context.Background())
			mu.Lock()
			stops[q.Proc] = stop
			mu.Unlock()
			go func() {
				out, code := s.Run(ctx, q.Start.Command, q.Start.ReadOnly)
				st := procStatus{Proc: q.Proc, Ended: true, Gone: true, Code: code, EndedAt: time.Now(), Bytes: int64(len(out))}
				if ctx.Err() != nil {
					st.Signal, st.Code = "SIGTERM", 143
				}
				_ = c.data(1, q.Proc, 0, []byte(out))
				_ = c.json(reply{Proc: q.Proc, Status: &st})
			}()
		}
		_ = c.json(r)
	}
}
