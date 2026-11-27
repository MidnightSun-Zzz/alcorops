//go:build embedweb

package alcorops

import (
	"embed"
	"io/fs"
)

//go:embed all:web/dist
var webDistEmbed embed.FS

// WebDistFS returns the embedded production frontend bundle from web/dist.
func WebDistFS() fs.FS {
	sub, err := fs.Sub(webDistEmbed, "web/dist")
	if err != nil {
		return nil
	}
	return sub
}
