package server

import (
	"embed"
	"io/fs"

	alcorops "github.com/alcorops/alcorops"
)

//go:embed all:assets/web
var webPlaceholderFS embed.FS

func WebFS() fs.FS {
	if dist := alcorops.WebDistFS(); dist != nil {
		return dist
	}
	sub, err := fs.Sub(webPlaceholderFS, "assets/web")
	if err != nil {
		return webPlaceholderFS
	}
	return sub
}

func TemplatesFS() fs.FS {
	return alcorops.TemplatesFS
}

func BuildSkillZip() ([]byte, error) {
	return alcorops.BuildSkillZip()
}

func AgentServiceUnit() []byte {
	return alcorops.AgentServiceUnit
}

func AgentInstallScript() []byte {
	return alcorops.AgentInstallScript
}
