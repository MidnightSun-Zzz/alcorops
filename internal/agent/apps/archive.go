package apps

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/docker/docker/api/types"

	"github.com/alcorops/alcorops/internal/shared/manifest"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

func isContainerActive(info types.ContainerJSON) bool {
	if info.State == nil {
		return false
	}
	if info.State.Running || info.State.Restarting || info.State.Paused {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(info.State.Status)) {
	case "running", "restarting", "paused":
		return true
	default:
		return false
	}
}

const archiveMetaFile = ".archive-meta.json"

type archiveMeta struct {
	ArchiveID      string    `json:"archive_id"`
	AppID          string    `json:"app_id"`
	Name           string    `json:"name"`
	Category       string    `json:"category,omitempty"`
	Runtime        string    `json:"runtime,omitempty"`
	InstancesCount int       `json:"instances_count"`
	Note           string    `json:"note,omitempty"`
	ArchivedAt     time.Time `json:"archived_at"`
}

// ArchiveApp retires a managed service by optionally stopping/removing its containers and moving its directory into <AppsRoot>/.archive.
func (m *Manager) ArchiveApp(ctx context.Context, appID string, req protocol.ArchiveAppRequest) (protocol.ArchiveAppResponse, error) {
	if err := manifest.ValidateAppID(appID); err != nil {
		return protocol.ArchiveAppResponse{}, err
	}
	appDir := filepath.Join(m.AppsRoot, appID)
	sm, err := manifest.LoadServiceYAML(filepath.Join(appDir, "service.yaml"))
	if err != nil {
		return protocol.ArchiveAppResponse{}, fmt.Errorf("app %q not found: %w", appID, err)
	}
	if sm.ID == "" {
		sm.ID = appID
	}
	insts, err := m.loadInstances(appDir, sm)
	if err != nil {
		return protocol.ArchiveAppResponse{}, err
	}

	containers, err := m.inspectAllContainers(ctx)
	if err != nil {
		return protocol.ArchiveAppResponse{}, fmt.Errorf("inspect containers before archive: %w", err)
	}
	var runningRefs []string
	for _, inst := range insts {
		for _, cname := range inst.ContainerNames() {
			info, exists := containers[cname]
			if !exists || !isContainerActive(info) {
				continue
			}
			managed := info.Config != nil && info.Config.Labels != nil && info.Config.Labels["alcorops.managed"] == "true"
			if !managed {
				return protocol.ArchiveAppResponse{}, fmt.Errorf("refusing to archive app %s with unmanaged legacy container %s", appID, cname)
			}
			runningRefs = append(runningRefs, inst.Ref())
			break
		}
	}
	if len(runningRefs) > 0 && !req.StopRunning {
		return protocol.ArchiveAppResponse{}, fmt.Errorf("app %s has active instances (%s); stop them first or pass stop_running=true", appID, strings.Join(runningRefs, ", "))
	}

	var stoppedIDs []string
	if req.StopRunning && (m.stopFn != nil || m.Docker != nil) {
		for _, inst := range insts {
			var stopErr error
			if m.stopFn != nil {
				_, stopErr = m.stopFn(ctx, appID, inst.InstanceID, protocol.ActionRequest{Remove: true})
			} else if m.Docker != nil {
				_, stopErr = m.Stop(ctx, appID, inst.InstanceID, protocol.ActionRequest{Remove: true})
			}
			if stopErr != nil {
				return protocol.ArchiveAppResponse{}, fmt.Errorf("stop instance %s before archive: %w", inst.Ref(), stopErr)
			}
			stoppedIDs = append(stoppedIDs, inst.InstanceID)
		}
		if m.inspectAllFn != nil || m.Docker != nil {
			afterContainers, err := m.inspectAllContainers(ctx)
			if err != nil {
				return protocol.ArchiveAppResponse{}, fmt.Errorf("verify containers stopped before archive: %w", err)
			}
			for _, inst := range insts {
				for _, cname := range inst.ContainerNames() {
					if info, exists := afterContainers[cname]; exists && isContainerActive(info) {
						return protocol.ArchiveAppResponse{}, fmt.Errorf("container %s is still active (%s) after stop; aborting archive", cname, info.State.Status)
					}
				}
			}
		}
	}

	archiveRoot := filepath.Join(m.AppsRoot, ".archive")
	if err := os.MkdirAll(archiveRoot, 0o755); err != nil {
		return protocol.ArchiveAppResponse{}, err
	}

	now := time.Now().UTC()
	baseID := fmt.Sprintf("%s-%s", appID, now.Format("20060102-150405"))
	archiveID := baseID
	dstDir := filepath.Join(archiveRoot, archiveID)
	for seq := 1; ; seq++ {
		if _, statErr := os.Stat(dstDir); os.IsNotExist(statErr) {
			break
		}
		archiveID = fmt.Sprintf("%s-%d", baseID, seq)
		dstDir = filepath.Join(archiveRoot, archiveID)
	}

	if err := os.Rename(appDir, dstDir); err != nil {
		return protocol.ArchiveAppResponse{}, fmt.Errorf("move %s to archive: %w", appID, err)
	}

	meta := archiveMeta{
		ArchiveID:      archiveID,
		AppID:          appID,
		Name:           sm.Name,
		Category:       sm.Category,
		Runtime:        sm.Runtime,
		InstancesCount: len(insts),
		Note:           strings.TrimSpace(req.Note),
		ArchivedAt:     now,
	}
	if metaBytes, merr := json.MarshalIndent(meta, "", "  "); merr == nil {
		_ = os.WriteFile(filepath.Join(dstDir, archiveMetaFile), metaBytes, 0o644)
	}

	return protocol.ArchiveAppResponse{
		OK:               true,
		ArchiveID:        archiveID,
		AppID:            appID,
		StoppedInstances: stoppedIDs,
		Message:          fmt.Sprintf("archived %s as %s", appID, archiveID),
	}, nil
}

// ListArchives lists archived service directories under <AppsRoot>/.archive sorted newest first.
func (m *Manager) ListArchives() ([]protocol.ArchivedAppInfo, error) {
	archiveRoot := filepath.Join(m.AppsRoot, ".archive")
	entries, err := os.ReadDir(archiveRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return []protocol.ArchivedAppInfo{}, nil
		}
		return nil, err
	}

	out := make([]protocol.ArchivedAppInfo, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		arcDir := filepath.Join(archiveRoot, e.Name())
		var item protocol.ArchivedAppInfo
		if metaBytes, rerr := os.ReadFile(filepath.Join(arcDir, archiveMetaFile)); rerr == nil {
			var meta archiveMeta
			if json.Unmarshal(metaBytes, &meta) == nil && meta.AppID != "" {
				item = protocol.ArchivedAppInfo{
					ArchiveID:      e.Name(),
					AppID:          meta.AppID,
					Name:           meta.Name,
					Category:       meta.Category,
					Runtime:        meta.Runtime,
					InstancesCount: meta.InstancesCount,
					Note:           meta.Note,
					ArchivedAt:     meta.ArchivedAt,
				}
			}
		}
		if item.AppID == "" {
			sm, serr := manifest.LoadServiceYAML(filepath.Join(arcDir, "service.yaml"))
			if serr != nil {
				continue
			}
			insts, _ := m.loadInstances(arcDir, sm)
			info, _ := e.Info()
			ts := time.Now().UTC()
			if info != nil {
				ts = info.ModTime().UTC()
			}
			appID := sm.ID
			if appID == "" {
				appID = e.Name()
			}
			item = protocol.ArchivedAppInfo{
				ArchiveID:      e.Name(),
				AppID:          appID,
				Name:           sm.Name,
				Category:       sm.Category,
				Runtime:        sm.Runtime,
				InstancesCount: len(insts),
				ArchivedAt:     ts,
			}
		}
		if item.Name == "" {
			item.Name = item.AppID
		}
		out = append(out, item)
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].ArchivedAt.Equal(out[j].ArchivedAt) {
			return out[i].ArchivedAt.After(out[j].ArchivedAt)
		}
		return out[i].ArchiveID > out[j].ArchiveID
	})
	return out, nil
}

// RestoreArchive restores an archived service directory back into <AppsRoot>/<appID> in stopped state.
func (m *Manager) RestoreArchive(_ context.Context, archiveID string) (protocol.ActionResponse, error) {
	archiveID = strings.TrimSpace(archiveID)
	if archiveID == "" || strings.Contains(archiveID, "..") || strings.ContainsAny(archiveID, `/\`) {
		return protocol.ActionResponse{}, fmt.Errorf("invalid archive id %q", archiveID)
	}
	srcDir := filepath.Join(m.AppsRoot, ".archive", archiveID)
	info, err := os.Stat(srcDir)
	if err != nil || !info.IsDir() {
		return protocol.ActionResponse{}, fmt.Errorf("archive %q not found", archiveID)
	}

	appID := ""
	if metaBytes, rerr := os.ReadFile(filepath.Join(srcDir, archiveMetaFile)); rerr == nil {
		var meta archiveMeta
		if json.Unmarshal(metaBytes, &meta) == nil {
			appID = strings.TrimSpace(meta.AppID)
		}
	}
	if appID == "" {
		if sm, serr := manifest.LoadServiceYAML(filepath.Join(srcDir, "service.yaml")); serr == nil {
			appID = strings.TrimSpace(sm.ID)
		}
	}
	if err := manifest.ValidateAppID(appID); err != nil {
		return protocol.ActionResponse{}, fmt.Errorf("invalid app_id in archive %q: %w", archiveID, err)
	}

	dstDir := filepath.Join(m.AppsRoot, appID)
	if _, statErr := os.Stat(dstDir); statErr == nil {
		return protocol.ActionResponse{}, fmt.Errorf("app %q already exists", appID)
	}

	_ = os.Remove(filepath.Join(srcDir, archiveMetaFile))
	if err := os.Rename(srcDir, dstDir); err != nil {
		return protocol.ActionResponse{}, fmt.Errorf("restore archive %q: %w", archiveID, err)
	}
	return protocol.ActionResponse{
		OK:      true,
		Message: fmt.Sprintf("restored %s from archive %s (stopped)", appID, archiveID),
	}, nil
}
