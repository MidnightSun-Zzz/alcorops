package alcorops

import (
	"archive/zip"
	"bytes"
	"embed"
	"io/fs"
	"path"
	"strings"
)

// TemplatesFS embeds the shared deployment templates under templates/.
//
//go:embed all:templates
var TemplatesFS embed.FS

// SkillFS embeds the standalone alcorops-model-deploy skill sources.
//
//go:embed all:skills/alcorops-model-deploy
var SkillFS embed.FS

// AgentServiceUnit embeds the systemd unit template for node agents.
//
//go:embed deploy/agent/alcorops-agent.service
var AgentServiceUnit []byte

// AgentInstallScript embeds the offline install script for node agents.
//
//go:embed deploy/agent/install-agent.sh
var AgentInstallScript []byte

// BuildSkillZip produces a self-contained alcorops-model-deploy.zip archive in memory,
// bundling skills/alcorops-model-deploy/ together with templates/ under alcorops-model-deploy/templates/.
func BuildSkillZip() ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	addTree := func(fsys fs.FS, srcRoot, dstPrefix string) error {
		return fs.WalkDir(fsys, srcRoot, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			base := path.Base(p)
			if base == ".DS_Store" || strings.HasPrefix(base, "._") {
				return nil
			}
			rel := strings.TrimPrefix(p, srcRoot)
			rel = strings.TrimPrefix(rel, "/")
			zipPath := path.Join(dstPrefix, rel)
			data, err := fs.ReadFile(fsys, p)
			if err != nil {
				return err
			}
			w, err := zw.Create(zipPath)
			if err != nil {
				return err
			}
			_, err = w.Write(data)
			return err
		})
	}

	if err := addTree(SkillFS, "skills/alcorops-model-deploy", "alcorops-model-deploy"); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := addTree(TemplatesFS, "templates", "alcorops-model-deploy/templates"); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
