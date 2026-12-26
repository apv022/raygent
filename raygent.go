// Package raygent holds Raygent's static assets: the Sol manifest (app.json) and the web UI
// (ui/). They are embedded so the single binary serves its own UI. The app itself is in
// internal/solapp.
package raygent

import (
	"embed"
	"io/fs"
)

// AppID is Raygent's Sol app id.
const AppID = "raygent"

// ManifestJSON is the app's app.json.
//
//go:embed app.json
var ManifestJSON []byte

//go:embed ui/*.html ui/*.js ui/*.css ui/*.svg ui/fonts ui/uikit
var uiFS embed.FS

// UI returns the web UI files, rooted at ui/ (the test suites under ui/test are not embedded).
func UI() fs.FS {
	sub, err := fs.Sub(uiFS, "ui")
	if err != nil {
		panic(err) // the embed pattern above guarantees ui/ exists
	}
	return sub
}
