//go:build !embedweb

package alcorops

import "io/fs"

// WebDistFS returns nil when built without -tags embedweb so tests and
// backend-only builds work without prebuilding web/dist.
func WebDistFS() fs.FS {
	return nil
}
