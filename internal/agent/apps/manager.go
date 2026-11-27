package apps

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/docker/docker/api/types"

	"github.com/alcorops/alcorops/internal/agent/accel"
	agentdocker "github.com/alcorops/alcorops/internal/agent/docker"
	"github.com/alcorops/alcorops/internal/shared/manifest"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

type Manager struct {
	AppsRoot   string
	ModelsRoot string
	Docker     *agentdocker.Client
	Prober     accel.Prober
}

func NewManager(appsRoot, modelsRoot string, dockerCli *agentdocker.Client, prober accel.Prober) *Manager {
	if appsRoot == "" {
		appsRoot = "/data/ai/apps"
	}
	if modelsRoot == "" {
		modelsRoot = "/data/ai/models"
	}
	return &Manager{
		AppsRoot:   appsRoot,
		ModelsRoot: modelsRoot,
		Docker:     dockerCli,
		Prober:     prober,
	}
}

type InstanceSpec struct {
	AppDir      string
	AppID       string
	Manifest    *manifest.ServiceManifest
	InstanceID  string
	EnvPath     string
	ComposePath string
	Env         map[string]string
	Project     string
}

func (s *InstanceSpec) Ref() string {
	return s.AppID + "#" + s.InstanceID
}

func (s *InstanceSpec) Port() string {
	return s.Env[s.Manifest.PortEnvKey()]
}

func (s *InstanceSpec) Devices() string {
	return s.Env["SVC_DEVICES"]
}

func (s *InstanceSpec) Version() string {
	if v := s.Env["SVC_VERSION"]; v != "" {
		return v
	}
	return "-"
}

func (s *InstanceSpec) StartupTimeout() time.Duration {
	if raw := s.Env["SVC_STARTUP_TIMEOUT"]; raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return time.Duration(n) * time.Second
		}
	}
	return time.Duration(s.Manifest.Lifecycle.StartupTimeout) * time.Second
}

func (s *InstanceSpec) ContainerNames() []string {
	return s.Manifest.ContainerNames(s.Project)
}

func (s *InstanceSpec) PrimaryContainer() string {
	return s.Manifest.PrimaryContainer(s.Project)
}

func (m *Manager) loadAppDirs() ([]string, []*manifest.ServiceManifest, error) {
	entries, err := os.ReadDir(m.AppsRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	var dirs []string
	var manifests []*manifest.ServiceManifest
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		appDir := filepath.Join(m.AppsRoot, e.Name())
		manifestPath := filepath.Join(appDir, "service.yaml")
		if _, err := os.Stat(manifestPath); err != nil {
			continue
		}
		sm, err := manifest.LoadServiceYAML(manifestPath)
		if err != nil {
			continue
		}
		if sm.ID == "" {
			sm.ID = e.Name()
		}
		dirs = append(dirs, appDir)
		manifests = append(manifests, sm)
	}
	return dirs, manifests, nil
}

func (m *Manager) loadInstances(appDir string, sm *manifest.ServiceManifest) ([]*InstanceSpec, error) {
	instDir := filepath.Join(appDir, "instances")
	entries, err := os.ReadDir(instDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var envFiles []string
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".env") {
			continue
		}
		envFiles = append(envFiles, e.Name())
	}
	sort.Slice(envFiles, func(i, j int) bool {
		si := strings.TrimSuffix(envFiles[i], ".env")
		sj := strings.TrimSuffix(envFiles[j], ".env")
		ni, ei := strconv.Atoi(si)
		nj, ej := strconv.Atoi(sj)
		if ei == nil && ej == nil {
			return ni < nj
		}
		return si < sj
	})

	out := make([]*InstanceSpec, 0, len(envFiles))
	for _, fname := range envFiles {
		instID := strings.TrimSuffix(fname, ".env")
		envPath := filepath.Join(instDir, fname)
		envMap, err := manifest.LoadEnvFile(envPath)
		if err != nil {
			return nil, err
		}
		project := envMap["COMPOSE_PROJECT_NAME"]
		if project == "" {
			if instID == "1" && !sm.MultiInstance {
				project = sm.ID
			} else {
				project = sm.ID + "-" + instID
			}
		}
		out = append(out, &InstanceSpec{
			AppDir:      appDir,
			AppID:       sm.ID,
			Manifest:    sm,
			InstanceID:  instID,
			EnvPath:     envPath,
			ComposePath: filepath.Join(appDir, "compose.yaml"),
			Env:         envMap,
			Project:     project,
		})
	}
	return out, nil
}

func (m *Manager) ResolveInstance(appID, instID string) (*InstanceSpec, error) {
	if err := manifest.ValidateAppID(appID); err != nil {
		return nil, err
	}
	appDir := filepath.Join(m.AppsRoot, appID)
	sm, err := manifest.LoadServiceYAML(filepath.Join(appDir, "service.yaml"))
	if err != nil {
		return nil, fmt.Errorf("app %q not found: %w", appID, err)
	}
	if sm.ID == "" {
		sm.ID = appID
	}
	insts, err := m.loadInstances(appDir, sm)
	if err != nil {
		return nil, err
	}
	for _, inst := range insts {
		if inst.InstanceID == instID {
			return inst, nil
		}
	}
	return nil, fmt.Errorf("instance %s#%s not found", appID, instID)
}

func (m *Manager) HardwareWithOwners(ctx context.Context) (protocol.HardwareSnapshot, error) {
	snap, err := m.Prober.Probe(ctx)
	if err != nil {
		return snap, err
	}
	if m.Docker == nil {
		return snap, nil
	}
	containers, derr := m.Docker.InspectAll(ctx)
	if derr != nil {
		return snap, nil
	}
	owners := make(map[int][]string)
	for name, info := range containers {
		if info.State == nil || info.State.Status != "running" {
			continue
		}
		tag := name
		if info.Config == nil || info.Config.Labels == nil || info.Config.Labels["alcorops.managed"] != "true" {
			tag = name + "(legacy)"
		}
		for _, idx := range agentdocker.ContainerDevices(info) {
			owners[idx] = append(owners[idx], tag)
		}
	}
	for i := range snap.Cards {
		list := owners[snap.Cards[i].Index]
		sort.Strings(list)
		if list == nil {
			list = []string{}
		}
		snap.Cards[i].Owners = list
	}
	return snap, nil
}

func (m *Manager) DiscoverApps(ctx context.Context) ([]protocol.AppSummary, error) {
	dirs, manifests, err := m.loadAppDirs()
	if err != nil {
		return nil, err
	}
	var containers map[string]types.ContainerJSON
	if m.Docker != nil {
		containers, _ = m.Docker.InspectAll(ctx)
	}
	if containers == nil {
		containers = map[string]types.ContainerJSON{}
	}

	apps := make([]protocol.AppSummary, 0, len(manifests))
	for i, sm := range manifests {
		insts, err := m.loadInstances(dirs[i], sm)
		if err != nil {
			continue
		}
		instSummaries := make([]protocol.InstanceSummary, 0, len(insts))
		for _, inst := range insts {
			cSpecs := sm.Containers
			if len(cSpecs) == 0 {
				cSpecs = []manifest.ContainerSpec{{Suffix: "", ComposeService: "app", Role: "primary"}}
			}
			cStates := make([]protocol.ContainerState, 0, len(cSpecs))
			var primaryInfo *types.ContainerJSON
			primaryState := protocol.ContainerState{Status: "not-created", Health: "-", Uptime: "-"}
			for _, cs := range cSpecs {
				cname := inst.Project + cs.Suffix
				var infoPtr *types.ContainerJSON
				if info, ok := containers[cname]; ok {
					infoCopy := info
					infoPtr = &infoCopy
				}
				st := agentdocker.ContainerSummary(cname, cs.Role, cs.ComposeService, infoPtr)
				cStates = append(cStates, st)
				if cs.Role == "primary" || primaryInfo == nil && len(cStates) == 1 {
					primaryInfo = infoPtr
					primaryState = st
				}
			}

			drifts := detectDrift(inst, primaryInfo)
			note := ""
			if len(drifts) > 0 {
				note = "DRIFT:" + strings.Join(drifts, ",")
			} else if primaryState.Status != "running" && inst.Port() != "" && portInUse(inst.Port()) {
				note = "port-occupied(legacy?)"
			}
			if drifts == nil {
				drifts = []string{}
			}
			instSummaries = append(instSummaries, protocol.InstanceSummary{
				AppID:      inst.AppID,
				InstanceID: inst.InstanceID,
				Ref:        inst.Ref(),
				Project:    inst.Project,
				Version:    inst.Version(),
				Port:       inst.Port(),
				Devices:    inst.Devices(),
				Status:     primaryState.Status,
				Health:     primaryState.Health,
				Uptime:     primaryState.Uptime,
				Managed:    primaryState.Managed,
				Drift:      drifts,
				Note:       note,
				Containers: cStates,
				EnvMasked:  manifest.MaskEnv(inst.Env),
			})
		}
		apps = append(apps, protocol.AppSummary{
			ID:               sm.ID,
			Name:             sm.Name,
			Category:         sm.Category,
			Runtime:          sm.Runtime,
			Topology:         sm.Topology,
			MultiInstance:    sm.MultiInstance,
			Accelerator:      sm.Accelerator,
			Network:          sm.Network,
			ConfigurableEnvs: sm.ConfigurableEnvs,
			API:              sm.API,
			Instances:        instSummaries,
		})
	}
	return apps, nil
}

func detectDrift(inst *InstanceSpec, info *types.ContainerJSON) []string {
	if info == nil || info.State == nil || info.State.Status != "running" || info.Config == nil {
		return nil
	}
	labels := info.Config.Labels
	if labels["alcorops.managed"] != "true" {
		return []string{"legacy-container"}
	}
	var drifts []string
	if labels["alcorops.devices"] != inst.Devices() {
		drifts = append(drifts, fmt.Sprintf("devices(%s->%s)", labels["alcorops.devices"], inst.Devices()))
	}
	if labels["alcorops.port"] != inst.Port() {
		drifts = append(drifts, fmt.Sprintf("port(%s->%s)", labels["alcorops.port"], inst.Port()))
	}
	if inst.Version() != "-" && labels["alcorops.service.version"] != inst.Version() {
		drifts = append(drifts, fmt.Sprintf("version(%s->%s)", labels["alcorops.service.version"], inst.Version()))
	}
	expectedImg := inst.Env["SVC_IMAGE"]
	if expectedImg == "" {
		expectedImg = inst.Env["SVC_API_IMAGE"]
	}
	if expectedImg != "" && info.Config.Image != "" && info.Config.Image != expectedImg {
		drifts = append(drifts, "image")
	}
	return drifts
}

func portInUse(portStr string) bool {
	port, err := strconv.Atoi(strings.TrimSpace(portStr))
	if err != nil || port <= 0 {
		return false
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 300*time.Millisecond)
	if err == nil {
		_ = conn.Close()
		return true
	}
	return false
}

func (m *Manager) loadPreStartHook(ctx context.Context, inst *InstanceSpec) (map[string]string, error) {
	hookRel := strings.TrimSpace(inst.Manifest.Lifecycle.PreStartHook)
	if hookRel == "" {
		return nil, nil
	}
	hookPath := filepath.Join(inst.AppDir, hookRel)
	if _, err := os.Stat(hookPath); err != nil {
		return nil, fmt.Errorf("pre_start_hook %q missing: %w", hookPath, err)
	}
	cmd := exec.CommandContext(ctx, "bash", hookPath)
	cmd.Dir = inst.AppDir
	cmd.Env = mergeEnvSlice(os.Environ(), inst.Env, map[string]string{
		"SVC_APP_DIR":  inst.AppDir,
		"SVC_ENV_FILE": inst.EnvPath,
	})
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("pre_start_hook failed: %v: %s", err, strings.TrimSpace(string(out)))
	}
	extra := make(map[string]string)
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			extra[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return extra, nil
}

func mergeEnvSlice(base []string, maps ...map[string]string) []string {
	merged := make([]string, 0, len(base)+16)
	merged = append(merged, base...)
	for _, mm := range maps {
		for k, v := range mm {
			merged = append(merged, k+"="+v)
		}
	}
	return merged
}

func (m *Manager) composeBaseArgs(inst *InstanceSpec) []string {
	return []string{
		"compose",
		"--project-name", inst.Project,
		"--project-directory", inst.AppDir,
		"--env-file", inst.EnvPath,
		"-f", inst.ComposePath,
	}
}

func (m *Manager) runCompose(ctx context.Context, inst *InstanceSpec, extraEnv map[string]string, subArgs ...string) (string, error) {
	args := append(m.composeBaseArgs(inst), subArgs...)
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = inst.AppDir
	cmd.Env = mergeEnvSlice(os.Environ(), extraEnv)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("docker %s failed: %w: %s", strings.Join(subArgs, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func (m *Manager) ValidateInstance(ctx context.Context, appID, instID string) protocol.ValidationResult {
	inst, err := m.ResolveInstance(appID, instID)
	if err != nil {
		return protocol.ValidationResult{Valid: false, Errors: []string{err.Error()}}
	}
	return m.validateSpec(ctx, inst)
}

func (m *Manager) validateSpec(ctx context.Context, inst *InstanceSpec) protocol.ValidationResult {
	var errs []string
	if _, err := os.Stat(inst.ComposePath); err != nil {
		errs = append(errs, "missing compose.yaml")
		return protocol.ValidationResult{Valid: false, Errors: errs}
	}
	for _, key := range []string{"COMPOSE_PROJECT_NAME", "SVC_INSTANCE_ID", "SVC_RESTART_POLICY"} {
		if strings.TrimSpace(inst.Env[key]) == "" {
			errs = append(errs, ".env missing "+key)
		}
	}
	imageKeys := 0
	for k, v := range inst.Env {
		if k == "SVC_IMAGE" || strings.HasSuffix(k, "_IMAGE") {
			imageKeys++
			if strings.TrimSpace(v) != "" && m.Docker != nil && !m.Docker.ImageExists(ctx, v) {
				errs = append(errs, fmt.Sprintf("local offline image not found for %s=%s", k, v))
			}
		}
	}
	if imageKeys == 0 {
		errs = append(errs, ".env has no *_IMAGE variable")
	}
	if modelDir := strings.TrimSpace(inst.Env["SVC_MODEL_HOST_DIR"]); modelDir != "" {
		if _, err := os.Stat(modelDir); err != nil {
			errs = append(errs, "SVC_MODEL_HOST_DIR not found: "+modelDir)
		}
	}
	extraEnv, err := m.loadPreStartHook(ctx, inst)
	if err != nil {
		errs = append(errs, err.Error())
	} else {
		if _, cerr := m.runCompose(ctx, inst, extraEnv, "config", "--quiet"); cerr != nil {
			errs = append(errs, "compose config invalid: "+cerr.Error())
		}
	}
	return protocol.ValidationResult{Valid: len(errs) == 0, Errors: errs}
}

func (m *Manager) detectCardConflicts(ctx context.Context, inst *InstanceSpec) ([]protocol.CardConflict, error) {
	wantCards := manifest.ParseDeviceList(inst.Devices())
	if len(wantCards) == 0 || m.Docker == nil {
		return nil, nil
	}
	wantSet := make(map[int]bool, len(wantCards))
	for _, c := range wantCards {
		wantSet[c] = true
	}
	myNames := make(map[string]bool)
	for _, n := range inst.ContainerNames() {
		myNames[n] = true
	}
	containers, err := m.Docker.InspectAll(ctx)
	if err != nil {
		return nil, err
	}
	busy := make(map[int][]string)
	for cname, info := range containers {
		if myNames[cname] || info.State == nil || info.State.Status != "running" {
			continue
		}
		for _, cidx := range agentdocker.ContainerDevices(info) {
			if wantSet[cidx] {
				busy[cidx] = append(busy[cidx], cname)
			}
		}
	}
	if len(busy) == 0 {
		return nil, nil
	}
	indices := make([]int, 0, len(busy))
	for k := range busy {
		indices = append(indices, k)
	}
	sort.Ints(indices)
	out := make([]protocol.CardConflict, 0, len(indices))
	for _, idx := range indices {
		sort.Strings(busy[idx])
		out = append(out, protocol.CardConflict{CardIndex: idx, Containers: busy[idx]})
	}
	return out, nil
}

func (m *Manager) waitHealthy(ctx context.Context, inst *InstanceSpec) error {
	timeout := inst.StartupTimeout()
	deadline := time.Now().Add(timeout)
	names := inst.ContainerNames()
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		allOK := true
		for _, cname := range names {
			info, exists, err := m.Docker.InspectOne(ctx, cname)
			if err != nil || !exists || info.State == nil {
				allOK = false
				break
			}
			st := info.State.Status
			if st == "exited" || st == "dead" || info.State.OOMKilled {
				return fmt.Errorf("container %s exited/OOMKilled during startup (status=%s, exit=%d)", cname, st, info.State.ExitCode)
			}
			if info.State.Health != nil {
				if info.State.Health.Status != "healthy" {
					allOK = false
					break
				}
			} else if st != "running" {
				allOK = false
				break
			}
		}
		if allOK {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	return fmt.Errorf("timed out waiting for %s to become healthy after %s", inst.Ref(), timeout)
}

func (m *Manager) Start(ctx context.Context, appID, instID string, req protocol.ActionRequest) (protocol.ActionResponse, error) {
	inst, err := m.ResolveInstance(appID, instID)
	if err != nil {
		return protocol.ActionResponse{}, err
	}
	val := m.validateSpec(ctx, inst)
	if !val.Valid {
		return protocol.ActionResponse{}, fmt.Errorf("validation failed: %s", strings.Join(val.Errors, "; "))
	}

	// Refuse if host port is occupied by another container (including legacy containers)
	if inst.Port() != "" && portInUse(inst.Port()) {
		info, exists, _ := m.Docker.InspectOne(ctx, inst.PrimaryContainer())
		running := exists && info.State != nil && info.State.Status == "running"
		if !running {
			return protocol.ActionResponse{}, fmt.Errorf("port %s is already occupied on host", inst.Port())
		}
	}

	conflicts, _ := m.detectCardConflicts(ctx, inst)
	extraEnv, err := m.loadPreStartHook(ctx, inst)
	if err != nil {
		return protocol.ActionResponse{}, err
	}
	if _, err := m.runCompose(ctx, inst, extraEnv, "up", "-d", "--no-recreate", "--pull", "never"); err != nil {
		return protocol.ActionResponse{Conflicts: conflicts}, err
	}
	if !req.NoWait {
		if err := m.waitHealthy(ctx, inst); err != nil {
			return protocol.ActionResponse{Conflicts: conflicts}, err
		}
	}
	return protocol.ActionResponse{
		OK:        true,
		Message:   fmt.Sprintf("started %s", inst.Ref()),
		Conflicts: conflicts,
	}, nil
}

func (m *Manager) Stop(ctx context.Context, appID, instID string, req protocol.ActionRequest) (protocol.ActionResponse, error) {
	inst, err := m.ResolveInstance(appID, instID)
	if err != nil {
		return protocol.ActionResponse{}, err
	}
	// Safety check: never stop an unmanaged legacy container by mistake
	if m.Docker != nil {
		if info, exists, _ := m.Docker.InspectOne(ctx, inst.PrimaryContainer()); exists {
			if info.Config == nil || info.Config.Labels == nil || info.Config.Labels["alcorops.managed"] != "true" {
				return protocol.ActionResponse{}, fmt.Errorf("refusing to stop unmanaged legacy container %s", inst.PrimaryContainer())
			}
		}
	}
	sub := []string{"stop"}
	if req.Remove {
		sub = []string{"down", "--remove-orphans"}
	}
	if _, err := m.runCompose(ctx, inst, nil, sub...); err != nil {
		return protocol.ActionResponse{}, err
	}
	return protocol.ActionResponse{OK: true, Message: fmt.Sprintf("stopped %s", inst.Ref())}, nil
}

func (m *Manager) Restart(ctx context.Context, appID, instID string, req protocol.ActionRequest) (protocol.ActionResponse, error) {
	inst, err := m.ResolveInstance(appID, instID)
	if err != nil {
		return protocol.ActionResponse{}, err
	}
	if _, err := m.runCompose(ctx, inst, nil, "restart"); err != nil {
		return protocol.ActionResponse{}, err
	}
	if !req.NoWait {
		if err := m.waitHealthy(ctx, inst); err != nil {
			return protocol.ActionResponse{}, err
		}
	}
	return protocol.ActionResponse{OK: true, Message: fmt.Sprintf("restarted %s", inst.Ref())}, nil
}

func (m *Manager) Recreate(ctx context.Context, appID, instID string, req protocol.ActionRequest) (protocol.ActionResponse, error) {
	inst, err := m.ResolveInstance(appID, instID)
	if err != nil {
		return protocol.ActionResponse{}, err
	}
	val := m.validateSpec(ctx, inst)
	if !val.Valid {
		return protocol.ActionResponse{}, fmt.Errorf("validation failed: %s", strings.Join(val.Errors, "; "))
	}

	var snapTag string
	if m.Docker != nil {
		if info, exists, _ := m.Docker.InspectOne(ctx, inst.PrimaryContainer()); exists {
			if info.Config == nil || info.Config.Labels == nil || info.Config.Labels["alcorops.managed"] != "true" {
				return protocol.ActionResponse{}, fmt.Errorf("refusing to recreate over unmanaged legacy container %s", inst.PrimaryContainer())
			}
			drifts := detectDrift(inst, &info)
			needSnap := req.Snapshot
			for _, d := range drifts {
				if strings.HasPrefix(d, "version(") || d == "image" {
					needSnap = true
					break
				}
			}
			if needSnap {
				oldVer := info.Config.Labels["alcorops.service.version"]
				if oldVer == "" {
					oldVer = "prev"
				}
				if tag, serr := m.SaveRevision(inst.AppDir, oldVer); serr == nil {
					snapTag = tag
				}
			}
		} else if req.Snapshot {
			if tag, serr := m.SaveRevision(inst.AppDir, inst.Version()); serr == nil {
				snapTag = tag
			}
		}
	}

	extraEnv, err := m.loadPreStartHook(ctx, inst)
	if err != nil {
		return protocol.ActionResponse{}, err
	}
	if _, err := m.runCompose(ctx, inst, extraEnv, "up", "-d", "--force-recreate", "--remove-orphans", "--pull", "never"); err != nil {
		return protocol.ActionResponse{SnapshotTag: snapTag}, err
	}
	if !req.NoWait {
		if err := m.waitHealthy(ctx, inst); err != nil {
			return protocol.ActionResponse{SnapshotTag: snapTag}, err
		}
	}
	return protocol.ActionResponse{
		OK:          true,
		Message:     fmt.Sprintf("recreated %s", inst.Ref()),
		SnapshotTag: snapTag,
	}, nil
}

func (m *Manager) UpdateConfig(ctx context.Context, appID, instID string, req protocol.UpdateConfigRequest) (protocol.UpdateConfigResponse, error) {
	inst, err := m.ResolveInstance(appID, instID)
	if err != nil {
		return protocol.UpdateConfigResponse{}, err
	}
	if len(req.Updates) == 0 {
		return protocol.UpdateConfigResponse{}, fmt.Errorf("updates map is empty")
	}

	cleaned := make(map[string]string, len(req.Updates))
	for k, v := range req.Updates {
		if !inst.Manifest.IsConfigurableKey(k) {
			return protocol.UpdateConfigResponse{}, fmt.Errorf("env key %q is not in configurable_envs whitelist", k)
		}
		if k == "SVC_DEVICES" {
			v = manifest.NormalizeDevices(v)
		}
		cleaned[k] = v
	}

	// Auto-sync SVC_TP_SIZE when SVC_DEVICES changes and SVC_TP_SIZE is present in .env but not explicitly overridden
	if newDevices, ok := cleaned["SVC_DEVICES"]; ok {
		if _, explicitTP := cleaned["SVC_TP_SIZE"]; !explicitTP {
			if _, hasTP := inst.Env["SVC_TP_SIZE"]; hasTP {
				cards := manifest.ParseDeviceList(newDevices)
				if len(cards) > 0 {
					cleaned["SVC_TP_SIZE"] = strconv.Itoa(len(cards))
				}
			}
		}
	}

	var snapTag string
	if req.Snapshot {
		tag, err := m.SaveRevision(inst.AppDir, inst.Version())
		if err != nil {
			return protocol.UpdateConfigResponse{}, err
		}
		snapTag = tag
	}

	if err := manifest.UpdateEnvFile(inst.EnvPath, cleaned); err != nil {
		return protocol.UpdateConfigResponse{}, err
	}
	updatedEnv, _ := manifest.LoadEnvFile(inst.EnvPath)

	resp := protocol.UpdateConfigResponse{
		OK:          true,
		Applied:     false,
		EnvMasked:   manifest.MaskEnv(updatedEnv),
		SnapshotTag: snapTag,
		Message:     fmt.Sprintf("saved config for %s (pending recreate)", inst.Ref()),
	}
	if req.Apply {
		actResp, err := m.Recreate(ctx, appID, instID, protocol.ActionRequest{
			Snapshot: false,
			NoWait:   req.NoWait,
		})
		if err != nil {
			return resp, err
		}
		resp.Applied = true
		if actResp.SnapshotTag != "" {
			resp.SnapshotTag = actResp.SnapshotTag
		}
		resp.Message = fmt.Sprintf("updated and recreated %s", inst.Ref())
	}
	return resp, nil
}

func (m *Manager) CreateInstance(ctx context.Context, appID string, req protocol.CreateInstanceRequest) (protocol.InstanceSummary, error) {
	if err := manifest.ValidateAppID(appID); err != nil {
		return protocol.InstanceSummary{}, err
	}
	appDir := filepath.Join(m.AppsRoot, appID)
	sm, err := manifest.LoadServiceYAML(filepath.Join(appDir, "service.yaml"))
	if err != nil {
		return protocol.InstanceSummary{}, err
	}
	instID := strings.TrimSpace(req.InstanceID)
	if instID == "" {
		// Auto pick next integer ID
		existing, _ := m.loadInstances(appDir, sm)
		maxID := 0
		for _, e := range existing {
			if n, err := strconv.Atoi(e.InstanceID); err == nil && n > maxID {
				maxID = n
			}
		}
		instID = strconv.Itoa(maxID + 1)
	}
	envPath := filepath.Join(appDir, "instances", instID+".env")
	if _, err := os.Stat(envPath); err == nil {
		return protocol.InstanceSummary{}, fmt.Errorf("instance %s#%s already exists", appID, instID)
	}

	cloneFrom := req.CloneFrom
	if cloneFrom == "" {
		cloneFrom = "1"
	}
	basePath := filepath.Join(appDir, "instances", cloneFrom+".env")
	if _, err := os.Stat(basePath); err != nil {
		basePath = filepath.Join(appDir, ".env.example")
	}
	baseData, err := os.ReadFile(basePath)
	if err != nil {
		return protocol.InstanceSummary{}, fmt.Errorf("cannot clone base env %s: %w", basePath, err)
	}
	if err := os.MkdirAll(filepath.Dir(envPath), 0o755); err != nil {
		return protocol.InstanceSummary{}, err
	}
	if err := os.WriteFile(envPath, baseData, 0o600); err != nil {
		return protocol.InstanceSummary{}, err
	}

	updates := map[string]string{
		"COMPOSE_PROJECT_NAME": appID + "-" + instID,
		"SVC_INSTANCE_ID":      instID,
	}
	for k, v := range req.Updates {
		if sm.IsConfigurableKey(k) {
			if k == "SVC_DEVICES" {
				v = manifest.NormalizeDevices(v)
			}
			updates[k] = v
		}
	}
	if err := manifest.UpdateEnvFile(envPath, updates); err != nil {
		return protocol.InstanceSummary{}, err
	}
	if req.Start {
		if _, err := m.Start(ctx, appID, instID, protocol.ActionRequest{}); err != nil {
			return protocol.InstanceSummary{}, err
		}
	}
	envMap, _ := manifest.LoadEnvFile(envPath)
	return protocol.InstanceSummary{
		AppID:      appID,
		InstanceID: instID,
		Ref:        appID + "#" + instID,
		Project:    envMap["COMPOSE_PROJECT_NAME"],
		Version:    envMap["SVC_VERSION"],
		Port:       envMap[sm.PortEnvKey()],
		Devices:    envMap["SVC_DEVICES"],
		Status:     "not-created",
		Health:     "-",
		Uptime:     "-",
		Drift:      []string{},
		EnvMasked:  manifest.MaskEnv(envMap),
	}, nil
}

func (m *Manager) DeleteInstance(ctx context.Context, appID, instID string) error {
	inst, err := m.ResolveInstance(appID, instID)
	if err != nil {
		return err
	}
	allInsts, err := m.loadInstances(inst.AppDir, inst.Manifest)
	if err != nil {
		return err
	}
	if len(allInsts) <= 1 {
		return fmt.Errorf("cannot delete the last remaining instance of %s", appID)
	}
	if _, err := m.Stop(ctx, appID, instID, protocol.ActionRequest{Remove: true}); err != nil {
		return err
	}
	return os.Remove(inst.EnvPath)
}

func (m *Manager) SaveRevision(appDir, label string) (string, error) {
	ts := time.Now().Format("20060102-150405")
	tag := strings.TrimSpace(label)
	if tag == "" || tag == "-" {
		tag = "snap"
	}
	tag = strings.ReplaceAll(tag, "/", "_")
	revName := fmt.Sprintf("%s-%s", tag, ts)
	revDir := filepath.Join(appDir, ".revisions", revName)
	if err := os.MkdirAll(filepath.Join(revDir, "instances"), 0o755); err != nil {
		return "", err
	}
	for _, fname := range []string{"service.yaml", "compose.yaml"} {
		src := filepath.Join(appDir, fname)
		if data, err := os.ReadFile(src); err == nil {
			_ = os.WriteFile(filepath.Join(revDir, fname), data, 0o644)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(appDir, "instances")); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".env") {
				continue
			}
			if data, err := os.ReadFile(filepath.Join(appDir, "instances", e.Name())); err == nil {
				_ = os.WriteFile(filepath.Join(revDir, "instances", e.Name()), data, 0o600)
			}
		}
	}
	if err := copyDirIfExists(filepath.Join(appDir, "config"), filepath.Join(revDir, "config")); err != nil {
		return "", err
	}
	return revName, nil
}

func (m *Manager) ListRevisions(appID string) ([]protocol.RevisionInfo, error) {
	if err := manifest.ValidateAppID(appID); err != nil {
		return nil, err
	}
	revRoot := filepath.Join(m.AppsRoot, appID, ".revisions")
	entries, err := os.ReadDir(revRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return []protocol.RevisionInfo{}, nil
		}
		return nil, err
	}
	out := make([]protocol.RevisionInfo, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, _ := e.Info()
		createdAt := time.Now()
		if info != nil {
			createdAt = info.ModTime().UTC()
		}
		revDir := filepath.Join(revRoot, e.Name())
		envMap, _ := manifest.LoadEnvFile(filepath.Join(revDir, "instances", "1.env"))
		composeBytes, _ := os.ReadFile(filepath.Join(revDir, "compose.yaml"))
		ver := envMap["SVC_VERSION"]
		out = append(out, protocol.RevisionInfo{
			Tag:         e.Name(),
			Version:     ver,
			CreatedAt:   createdAt,
			EnvMasked:   manifest.MaskEnv(envMap),
			ComposeYAML: string(composeBytes),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Tag > out[j].Tag
	})
	return out, nil
}

func (m *Manager) Rollback(ctx context.Context, appID string, req protocol.RollbackRequest) (protocol.ActionResponse, error) {
	if err := manifest.ValidateAppID(appID); err != nil {
		return protocol.ActionResponse{}, err
	}
	if strings.TrimSpace(req.Revision) == "" || strings.Contains(req.Revision, "..") || strings.Contains(req.Revision, "/") {
		return protocol.ActionResponse{}, fmt.Errorf("invalid revision tag %q", req.Revision)
	}
	appDir := filepath.Join(m.AppsRoot, appID)
	srcDir := filepath.Join(appDir, ".revisions", req.Revision)
	if _, err := os.Stat(srcDir); err != nil {
		return protocol.ActionResponse{}, fmt.Errorf("revision %q not found", req.Revision)
	}

	preTag, err := m.SaveRevision(appDir, "pre-rollback")
	if err != nil {
		return protocol.ActionResponse{}, err
	}
	for _, fname := range []string{"service.yaml", "compose.yaml"} {
		if data, err := os.ReadFile(filepath.Join(srcDir, fname)); err == nil {
			if err := os.WriteFile(filepath.Join(appDir, fname), data, 0o644); err != nil {
				return protocol.ActionResponse{}, err
			}
		}
	}
	srcInstDir := filepath.Join(srcDir, "instances")
	dstInstDir := filepath.Join(appDir, "instances")
	if entries, err := os.ReadDir(srcInstDir); err == nil {
		if oldEntries, err := os.ReadDir(dstInstDir); err == nil {
			for _, oe := range oldEntries {
				if strings.HasSuffix(oe.Name(), ".env") {
					_ = os.Remove(filepath.Join(dstInstDir, oe.Name()))
				}
			}
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".env") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(srcInstDir, e.Name()))
			if err != nil {
				return protocol.ActionResponse{}, err
			}
			if err := os.WriteFile(filepath.Join(dstInstDir, e.Name()), data, 0o600); err != nil {
				return protocol.ActionResponse{}, err
			}
		}
	}
	if _, err := os.Stat(filepath.Join(srcDir, "config")); err == nil {
		_ = os.RemoveAll(filepath.Join(appDir, "config"))
		if err := copyDirIfExists(filepath.Join(srcDir, "config"), filepath.Join(appDir, "config")); err != nil {
			return protocol.ActionResponse{}, err
		}
	}

	// Recreate all instances of this app
	sm, err := manifest.LoadServiceYAML(filepath.Join(appDir, "service.yaml"))
	if err != nil {
		return protocol.ActionResponse{}, err
	}
	insts, err := m.loadInstances(appDir, sm)
	if err != nil {
		return protocol.ActionResponse{}, err
	}
	if m.Docker != nil {
		for _, inst := range insts {
			if _, err := m.Recreate(ctx, appID, inst.InstanceID, protocol.ActionRequest{Snapshot: false, NoWait: req.NoWait}); err != nil {
				return protocol.ActionResponse{SnapshotTag: preTag}, err
			}
		}
	}
	return protocol.ActionResponse{
		OK:          true,
		Message:     fmt.Sprintf("rolled back %s to %s", appID, req.Revision),
		SnapshotTag: preTag,
	}, nil
}

func (m *Manager) DeployApp(ctx context.Context, req protocol.DeployAppRequest) (protocol.ActionResponse, error) {
	if err := manifest.ValidateAppID(req.AppID); err != nil {
		return protocol.ActionResponse{}, err
	}
	appDir := filepath.Join(m.AppsRoot, req.AppID)
	if _, err := os.Stat(appDir); err == nil {
		return protocol.ActionResponse{}, fmt.Errorf("app %q already exists", req.AppID)
	}
	if _, err := manifest.ParseServiceYAML([]byte(req.ServiceYAML)); err != nil {
		return protocol.ActionResponse{}, fmt.Errorf("invalid service.yaml: %w", err)
	}
	if strings.TrimSpace(req.ComposeYAML) == "" {
		return protocol.ActionResponse{}, fmt.Errorf("compose_yaml is required")
	}
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		return protocol.ActionResponse{}, err
	}
	if err := os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte(req.ServiceYAML), 0o644); err != nil {
		return protocol.ActionResponse{}, err
	}
	if err := os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(req.ComposeYAML), 0o644); err != nil {
		return protocol.ActionResponse{}, err
	}
	envMap := make(map[string]string, len(req.Env)+2)
	for k, v := range req.Env {
		envMap[k] = v
	}
	if envMap["COMPOSE_PROJECT_NAME"] == "" {
		envMap["COMPOSE_PROJECT_NAME"] = req.AppID + "-1"
	}
	if envMap["SVC_INSTANCE_ID"] == "" {
		envMap["SVC_INSTANCE_ID"] = "1"
	}
	if envMap["SVC_RESTART_POLICY"] == "" {
		envMap["SVC_RESTART_POLICY"] = "unless-stopped"
	}
	if err := manifest.UpdateEnvFile(filepath.Join(appDir, "instances", "1.env"), envMap); err != nil {
		return protocol.ActionResponse{}, err
	}
	_ = manifest.UpdateEnvFile(filepath.Join(appDir, ".env.example"), manifest.MaskEnv(envMap))
	_ = os.Chmod(filepath.Join(appDir, ".env.example"), 0o644)

	val := m.ValidateInstance(ctx, req.AppID, "1")
	if !val.Valid {
		return protocol.ActionResponse{}, fmt.Errorf("deployed files failed offline validation: %s", strings.Join(val.Errors, "; "))
	}
	if req.Start {
		return m.Start(ctx, req.AppID, "1", protocol.ActionRequest{NoWait: req.NoWait})
	}
	return protocol.ActionResponse{OK: true, Message: fmt.Sprintf("deployed %s (validated offline)", req.AppID)}, nil
}

func (m *Manager) ListModels() ([]protocol.ModelDirInfo, error) {
	entries, err := os.ReadDir(m.ModelsRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return []protocol.ModelDirInfo{}, nil
		}
		return nil, err
	}
	out := make([]protocol.ModelDirInfo, 0, len(entries))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, _ := e.Info()
		modTime := time.Time{}
		if info != nil {
			modTime = info.ModTime().UTC()
		}
		out = append(out, protocol.ModelDirInfo{
			Name:       e.Name(),
			Path:       filepath.Join(m.ModelsRoot, e.Name()),
			IsDir:      e.IsDir(),
			ModifiedAt: modTime,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// StreamInstanceLogs streams SSE events for all containers belonging to an instance.
func (m *Manager) StreamInstanceLogs(ctx context.Context, appID, instID, tail string, follow bool, w io.Writer, flusher http.Flusher) error {
	inst, err := m.ResolveInstance(appID, instID)
	if err != nil {
		return err
	}
	if m.Docker == nil {
		return fmt.Errorf("docker client unavailable")
	}
	names := inst.ContainerNames()
	var writeMu sync.Mutex
	writeEvent := func(container, stream, line string) {
		payload, _ := json.Marshal(map[string]string{
			"container": container,
			"stream":    stream,
			"line":      line,
			"ts":        time.Now().UTC().Format(time.RFC3339Nano),
		})
		writeMu.Lock()
		defer writeMu.Unlock()
		_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\n", payload)
		if flusher != nil {
			flusher.Flush()
		}
	}

	var wg sync.WaitGroup
	var firstErr error
	var errMu sync.Mutex
	for _, cname := range names {
		_, exists, err := m.Docker.InspectOne(ctx, cname)
		if err != nil || !exists {
			continue
		}
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			if err := m.Docker.StreamLogs(ctx, name, tail, follow, func(stream, line string) {
				writeEvent(name, stream, line)
			}); err != nil && ctx.Err() == nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
			}
		}(cname)
	}
	wg.Wait()
	return firstErr
}

func copyDirIfExists(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.IsDir() {
		return nil
	}
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}
