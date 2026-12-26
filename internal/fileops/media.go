package fileops

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os/exec"
	"strings"
	"time"
)

func mediaKind(head []byte) string {
	switch {
	case bytes.HasPrefix(head, []byte("%PDF-")):
		return "pdf"
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")), bytes.HasPrefix(head, []byte("\xff\xd8\xff")), bytes.HasPrefix(head, []byte("GIF8")):
		return "image"
	case len(head) > 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return "webp"
	}
	return ""
}

// readMedia says what can be known about a picture or PDF without a model that sees.
func readMedia(ctx context.Context, q Request, kind string, r io.Reader, size int64) Result {
	if size > maxFile {
		return failf("%s is larger than %d MiB", q.show(q.Path), maxFile>>20)
	}
	b, err := io.ReadAll(io.LimitReader(r, maxFile))
	if err != nil {
		return q.why(q.Path, err)
	}
	switch kind {
	case "pdf":
		page := max(q.Offset, 1)
		bin, err := exec.LookPath("pdftotext")
		if err != nil {
			return failf("%s is a PDF of %d bytes. Its text needs pdftotext: install poppler-utils, then read it again", q.show(q.Path), size)
		}
		ctx, stop := context.WithTimeout(ctx, 20*time.Second)
		defer stop()
		last := page
		if q.Limit > 1 {
			last = page + min(q.Limit, 50) - 1
		}
		cmd := exec.CommandContext(ctx, bin, "-layout", "-f", fmt.Sprint(page), "-l", fmt.Sprint(last), "-", "-")
		cmd.Stdin = bytes.NewReader(b)
		out, err := cmd.Output()
		if err != nil {
			return failf("page %d of %s could not be read: it may not exist, or the file is encrypted or damaged", page, q.show(q.Path))
		}
		s := strings.TrimSpace(strings.ToValidUTF8(string(out), "\uFFFD"))
		if s == "" {
			s = "(no text on this page; it may be a scan)"
		}
		if len(s) > MaxBytes {
			s = strings.ToValidUTF8(s[:MaxBytes], "") + "\n[cut; read fewer pages]"
		}
		return Result{Text: fmt.Sprintf("[text of page %d to %d, extracted, not seen]\n%s", page, last, s)}
	case "webp":
		return Result{Text: fmt.Sprintf("%s is a WebP picture of %d bytes. Convert it to PNG to inspect it", q.show(q.Path), size)}
	}
	c, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return failf("%s looks like a picture but does not decode: %v", q.show(q.Path), err)
	}
	head := fmt.Sprintf("%s picture, %d x %d pixels, %d bytes.", strings.ToUpper(format), c.Width, c.Height, size)
	if c.Width*c.Height > 40_000_000 {
		return Result{Text: head + " Too large to sample."}
	}
	im, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return failf("%s The pixels do not decode: %v", head, err)
	}
	area, what := im.Bounds(), "the whole picture"
	if q.Region != [4]int{} {
		g := image.Rect(q.Region[0], q.Region[1], q.Region[0]+q.Region[2], q.Region[1]+q.Region[3]).Add(area.Min)
		if g.Empty() || !g.In(area) {
			return failf("%s The region is outside it", head)
		}
		area, what = g, fmt.Sprintf("the region %v", q.Region)
	}
	var s strings.Builder
	fmt.Fprintf(&s, "%s\nAverage colours of %s in a 4 by 4 grid, top left first (you cannot see it, so do not describe its content):", head, what)
	for y := range 4 {
		s.WriteString("\n")
		for x := range 4 {
			cell := image.Rect(area.Min.X+x*area.Dx()/4, area.Min.Y+y*area.Dy()/4, area.Min.X+max((x+1)*area.Dx()/4, x*area.Dx()/4+1), area.Min.Y+max((y+1)*area.Dy()/4, y*area.Dy()/4+1))
			var r, g, bl, a, n uint64
			step := max(1, cell.Dx()*cell.Dy()/4096)
			for i := 0; i < cell.Dx()*cell.Dy(); i += step {
				cr, cg, cb, ca := im.At(cell.Min.X+i%cell.Dx(), cell.Min.Y+i/cell.Dx()).RGBA()
				r, g, bl, a, n = r+uint64(cr>>8), g+uint64(cg>>8), bl+uint64(cb>>8), a+uint64(ca>>8), n+1
			}
			n = max(n, 1)
			fmt.Fprintf(&s, " #%02x%02x%02x%02x", r/n, g/n, bl/n, a/n)
		}
	}
	return Result{Text: s.String()}
}
