package remote

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"time"

	"github.com/apv022/raygent/internal/drive"
	"github.com/apv022/sol/sdk/go/sol"
)

const driveCapability = "private-files-v1"

type DriveHost interface {
	AllowModel(context.Context, sol.Caller, string) bool
	ReadSelection(context.Context, sol.Caller, drive.Selection) drive.Result
}

func SendSelection(ctx context.Context, dial DialFunc, q drive.Selection) drive.Result {
	fail := drive.Result{Problem: "Check the paired runner connection and update Raygent on both devices."}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	conn, err := dial(ctx)
	if err != nil {
		return fail
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	var ready receipt
	var reply struct {
		Device string
		Result *drive.Result
	}
	dec := json.NewDecoder(io.LimitReader(conn, 512<<10))
	if q.Device == "" || writeLine(conn, request{M: driveCapability, Device: q.Device}) != nil || dec.Decode(&ready) != nil || ready.Device != q.Device || writeLine(conn, q) != nil || dec.Decode(&reply) != nil || reply.Device != q.Device || reply.Result == nil {
		return fail
	}
	return *reply.Result
}

func receiveSelection(ctx context.Context, conn net.Conn, br *bufio.Reader, h DriveHost, c sol.Caller, id string) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	if id == "" || !h.AllowModel(ctx, c, id) || writeLine(conn, receipt{Device: id}) != nil {
		return
	}
	var q drive.Selection
	line, err := br.ReadSlice('\n')
	if err != nil {
		return
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || q.Device != id {
		return
	}
	go func() { var b [1]byte; br.Read(b[:]); cancel() }()
	writeLine(conn, struct {
		Device string
		Result drive.Result
	}{id, h.ReadSelection(ctx, c, q)})
}
