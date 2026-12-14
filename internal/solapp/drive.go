package solapp

import (
	"context"
	"errors"

	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/drive"
	"github.com/apv022/sol/sdk/go/sol"
)

// actArtifactToDrive saves one artifact revision as a file in the owner's Sol Drive, through the
// Files app's own actions (so Sol's scopes and approvals apply). It never overwrites, confirms
// the write, and answers with the saved path and the Files link; a failure says whether to retry.
// The file is the user's from then on: deleting the chat or the artifact does not touch it.
func (a *App) actArtifactToDrive(ctx context.Context, c sol.Call) (any, error) {
	st, err := a.store()
	if err != nil {
		return nil, err
	}
	var in struct {
		ID      string `json:"id"`
		Rev     int    `json:"rev"`
		Folder  string `json:"folder"`
		Purpose string `json:"purpose"`
		Name    string `json:"name"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if a.cfg.Drive == nil {
		return nil, sol.Errorf("not_implemented", "saving to Sol Drive needs Raygent connected to Sol with the Files app")
	}
	meta, body, err := st.ArtifactContent(ctx, in.ID, in.Rev)
	if err != nil {
		return nil, artifactError(err)
	}
	ext := "md"
	if meta.Kind == artifact.HTML {
		ext = "html"
	}
	title := meta.Title
	if in.Name != "" {
		title = in.Name
	}
	p := drive.Document
	if in.Purpose == "download" {
		p = drive.Download
	} else if in.Purpose != "" && in.Purpose != "document" {
		return nil, sol.Errorf("bad_request", "purpose is document or download")
	}
	if c.DryRun {
		return map[string]any{"dry_run": true, "would": "save " + drive.FileName(title, ext) + " to your Sol Drive"}, nil
	}
	saved, err := drive.Save(ctx, a.cfg.Drive, drive.Request{Title: title, Ext: ext, Text: string(body), Folder: in.Folder, Purpose: p})
	if err != nil {
		var de *drive.Error
		if errors.As(err, &de) && de.Retry {
			return nil, sol.Errorf("unavailable", de.Msg)
		}
		return nil, sol.Errorf("bad_request", err.Error())
	}
	return map[string]any{"saved": saved, "rev": meta.Rev}, nil
}
