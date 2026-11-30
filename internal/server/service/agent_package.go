package service

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/alcorops/alcorops/internal/shared/protocol"
	"golang.org/x/mod/semver"
)

var buildVersionPattern = regexp.MustCompile(`^[A-Za-z0-9._+~/:-]+$`)

type agentPackage struct {
	path    string
	version string
	builtAt time.Time
}

func (s *Service) resolveAgentPackage(arch string) (agentPackage, error) {
	path, err := s.resolveAgentBinaryForArch(arch)
	if err != nil {
		return agentPackage{}, err
	}
	metadata, err := os.ReadFile(path + ".version")
	if err != nil {
		return agentPackage{}, fmt.Errorf("read version for %s: %w", path, err)
	}
	version, built, ok := strings.Cut(strings.TrimSpace(string(metadata)), "\n")
	if !ok || !buildVersionPattern.MatchString(version) {
		return agentPackage{}, fmt.Errorf("invalid version metadata for %s", path)
	}
	builtAt, err := time.Parse(time.RFC3339, built)
	if err != nil && built != "unknown" {
		return agentPackage{}, fmt.Errorf("parse build time for %s: %w", path, err)
	}
	return agentPackage{path: path, version: version, builtAt: builtAt}, nil
}

func (pkg agentPackage) newerThan(hb protocol.HeartbeatPayload) bool {
	if pkg.version == "" || hb.AgentVersion == "" || pkg.version == hb.AgentVersion {
		return false
	}
	if cmp, comparable := compareReleaseVersions(pkg.version, hb.AgentVersion); comparable {
		return cmp > 0
	}
	installed, err := time.Parse(time.RFC3339, hb.AgentBuildTime)
	return err == nil && pkg.builtAt.After(installed)
}

func compareReleaseVersions(target, current string) (int, bool) {
	if !strings.HasPrefix(target, "v") {
		target = "v" + target
	}
	if !strings.HasPrefix(current, "v") {
		current = "v" + current
	}
	if !semver.IsValid(target) || !semver.IsValid(current) ||
		semver.Prerelease(target) != "" || semver.Prerelease(current) != "" {
		return 0, false
	}
	return semver.Compare(target, current), true
}
