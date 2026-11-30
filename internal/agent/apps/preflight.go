package apps

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"

	"github.com/alcorops/alcorops/internal/shared/manifest"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

func (m *Manager) inspectInstancePreflight(
	ctx context.Context,
	inst *InstanceSpec,
	excludeNames map[string]bool,
	containers map[string]types.ContainerJSON,
	stopConflicts bool,
	freedPorts map[string]bool,
) protocol.PreflightInstanceReport {
	report := protocol.PreflightInstanceReport{
		InstanceID: inst.InstanceID,
		Ref:        inst.Ref(),
		Port:       inst.Port(),
		Devices:    inst.Devices(),
		OK:         true,
	}

	val := m.validateSpec(ctx, inst)
	if !val.Valid {
		report.Errors = append(report.Errors, val.Errors...)
	}

	if occupied, owner := m.isPortOccupiedWithFreed(inst.Port(), excludeNames, containers, freedPorts); occupied {
		report.Errors = append(report.Errors, fmt.Sprintf("端口 %s 已被 %s 占用", inst.Port(), owner))
	}

	wantCards := manifest.ParseDeviceList(inst.Devices())
	conflicts, legacyNames, _ := classifyCardConflicts(wantCards, excludeNames, containers)
	if len(conflicts) > 0 {
		report.Conflicts = conflicts
		if stopConflicts && len(legacyNames) > 0 {
			report.Errors = append(report.Errors, fmt.Sprintf("目标卡被受保护的存量容器占用，禁止自动停止: %s", strings.Join(legacyNames, ", ")))
		} else {
			for _, c := range conflicts {
				if stopConflicts {
					report.Warnings = append(report.Warnings, fmt.Sprintf("加速卡 %d 被 %s 占用（提交时将先停止冲突纳管实例）", c.CardIndex, strings.Join(c.Containers, ", ")))
				} else {
					report.Warnings = append(report.Warnings, fmt.Sprintf("加速卡 %d 当前正被 %s 使用", c.CardIndex, strings.Join(c.Containers, ", ")))
				}
			}
		}
	}

	report.OK = len(report.Errors) == 0
	return report
}

// PreflightDeploy validates images, model paths, compose config, host ports, and card conflicts before writing files.
func (m *Manager) PreflightDeploy(ctx context.Context, req protocol.DeployAppRequest) protocol.PreflightResponse {
	resp := protocol.PreflightResponse{
		OK:        false,
		Instances: []protocol.PreflightInstanceReport{},
	}

	if err := manifest.ValidateAppID(req.AppID); err != nil {
		resp.Errors = append(resp.Errors, err.Error())
		return resp
	}
	if _, err := os.Stat(filepath.Join(m.AppsRoot, req.AppID)); err == nil {
		resp.Errors = append(resp.Errors, fmt.Sprintf("服务 %q 已存在", req.AppID))
		return resp
	}
	sm, err := manifest.ParseServiceYAML([]byte(req.ServiceYAML))
	if err != nil {
		resp.Errors = append(resp.Errors, fmt.Sprintf("service.yaml 无效: %v", err))
		return resp
	}
	if sm.ID == "" {
		sm.ID = req.AppID
	}
	if strings.TrimSpace(req.ComposeYAML) == "" {
		resp.Errors = append(resp.Errors, "compose_yaml 不能为空")
		return resp
	}

	instEnvs := req.Instances
	if len(instEnvs) == 0 {
		instEnvs = []map[string]string{req.Env}
	}
	if len(instEnvs) > 1 && !sm.MultiInstance {
		resp.Errors = append(resp.Errors, fmt.Sprintf("部署 %d 个实例前需在 service.yaml 中开启 multi_instance: true", len(instEnvs)))
		return resp
	}
	if len(instEnvs) > 1 || sm.MultiInstance {
		if err := validateComposeForMultiInstance([]byte(req.ComposeYAML), sm.PortEnvKey()); err != nil {
			resp.Errors = append(resp.Errors, err.Error())
			return resp
		}
	}

	tmpDir, err := os.MkdirTemp("", "alcorops-preflight-*")
	if err != nil {
		resp.Errors = append(resp.Errors, err.Error())
		return resp
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	if err := os.MkdirAll(filepath.Join(tmpDir, "instances"), 0o755); err != nil {
		resp.Errors = append(resp.Errors, err.Error())
		return resp
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "service.yaml"), []byte(req.ServiceYAML), 0o644); err != nil {
		resp.Errors = append(resp.Errors, err.Error())
		return resp
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "compose.yaml"), []byte(req.ComposeYAML), 0o644); err != nil {
		resp.Errors = append(resp.Errors, err.Error())
		return resp
	}

	containers, err := m.inspectAllContainers(ctx)
	if err != nil {
		resp.Errors = append(resp.Errors, fmt.Sprintf("检查节点容器状态失败: %v", err))
		return resp
	}
	seenIDs := make(map[string]bool, len(instEnvs))
	portOwners := make(map[string][]int)
	deviceOwners := make(map[int][]string)
	specs := make([]*InstanceSpec, 0, len(instEnvs))

	for i, srcEnv := range instEnvs {
		envMap := make(map[string]string, len(srcEnv)+3)
		for k, v := range srcEnv {
			envMap[k] = v
		}
		instID := strings.TrimSpace(envMap["SVC_INSTANCE_ID"])
		if instID == "" {
			instID = strconv.Itoa(i + 1)
			envMap["SVC_INSTANCE_ID"] = instID
		}
		if strings.ContainsAny(instID, "/\\.") {
			resp.Errors = append(resp.Errors, fmt.Sprintf("实例 ID %q 非法", instID))
			return resp
		}
		if seenIDs[instID] {
			resp.Errors = append(resp.Errors, fmt.Sprintf("存在重复实例 ID %q", instID))
			return resp
		}
		seenIDs[instID] = true

		if envMap["COMPOSE_PROJECT_NAME"] == "" {
			if len(instEnvs) == 1 && !sm.MultiInstance {
				envMap["COMPOSE_PROJECT_NAME"] = req.AppID
			} else {
				envMap["COMPOSE_PROJECT_NAME"] = req.AppID + "-" + instID
			}
		}
		if envMap["SVC_RESTART_POLICY"] == "" {
			envMap["SVC_RESTART_POLICY"] = "unless-stopped"
		}

		envPath := filepath.Join(tmpDir, "instances", instID+".env")
		if err := manifest.UpdateEnvFile(envPath, envMap); err != nil {
			resp.Errors = append(resp.Errors, err.Error())
			return resp
		}
		loadedEnv, _ := manifest.LoadEnvFile(envPath)
		spec := &InstanceSpec{
			AppDir:      tmpDir,
			AppID:       req.AppID,
			Manifest:    sm,
			InstanceID:  instID,
			EnvPath:     envPath,
			ComposePath: filepath.Join(tmpDir, "compose.yaml"),
			Env:         loadedEnv,
			Project:     loadedEnv["COMPOSE_PROJECT_NAME"],
		}
		if p := strings.TrimSpace(spec.Port()); p != "" {
			portOwners[p] = append(portOwners[p], i)
		}
		for _, d := range manifest.ParseDeviceList(spec.Devices()) {
			deviceOwners[d] = append(deviceOwners[d], instID)
		}
		specs = append(specs, spec)
	}

	allOK := true
	for i, spec := range specs {
		myNames := make(map[string]bool)
		for _, cname := range spec.ContainerNames() {
			myNames[cname] = true
		}
		report := m.inspectInstancePreflight(ctx, spec, myNames, containers, req.StopConflicts, nil)
		if p := strings.TrimSpace(spec.Port()); p != "" && len(portOwners[p]) > 1 {
			report.Errors = append(report.Errors, fmt.Sprintf("实例间端口 %s 冲突", p))
		}
		for _, d := range manifest.ParseDeviceList(spec.Devices()) {
			if owners := deviceOwners[d]; len(owners) > 1 {
				report.Warnings = append(report.Warnings, fmt.Sprintf("加速卡 %d 在本次部署的多个实例间共用 (%s)", d, strings.Join(owners, ", ")))
			}
		}
		report.OK = len(report.Errors) == 0
		if !report.OK {
			allOK = false
		}
		_ = i
		resp.Instances = append(resp.Instances, report)
	}

	resp.OK = len(resp.Errors) == 0 && allOK
	return resp
}

// PreflightInstance checks an instance configuration edit/recreate before modifying files on disk.
func (m *Manager) PreflightInstance(ctx context.Context, appID, instID string, req protocol.InstancePreflightRequest) protocol.PreflightResponse {
	resp := protocol.PreflightResponse{
		OK:        false,
		Instances: []protocol.PreflightInstanceReport{},
	}

	inst, err := m.ResolveInstance(appID, instID)
	if err != nil {
		resp.Errors = append(resp.Errors, err.Error())
		return resp
	}

	mergedEnv := make(map[string]string, len(inst.Env)+len(req.Updates)+1)
	for k, v := range inst.Env {
		mergedEnv[k] = v
	}

	cleaned := make(map[string]string, len(req.Updates))
	for k, v := range req.Updates {
		if !inst.Manifest.IsConfigurableKey(k) {
			resp.Errors = append(resp.Errors, fmt.Sprintf("env key %q is not in configurable_envs whitelist", k))
			return resp
		}
		if k == "SVC_DEVICES" {
			v = manifest.NormalizeDevices(v)
		}
		cleaned[k] = v
		mergedEnv[k] = v
	}
	if newDevices, ok := cleaned["SVC_DEVICES"]; ok {
		if _, explicitTP := cleaned["SVC_TP_SIZE"]; !explicitTP {
			if _, hasTP := inst.Env["SVC_TP_SIZE"]; hasTP {
				cards := manifest.ParseDeviceList(newDevices)
				if len(cards) > 0 {
					mergedEnv["SVC_TP_SIZE"] = strconv.Itoa(len(cards))
				}
			}
		}
	}

	tmpEnv, err := os.CreateTemp("", "alcorops-inst-preflight-*.env")
	if err != nil {
		resp.Errors = append(resp.Errors, err.Error())
		return resp
	}
	tmpEnvPath := tmpEnv.Name()
	_ = tmpEnv.Close()
	defer func() { _ = os.Remove(tmpEnvPath) }()

	if err := manifest.UpdateEnvFile(tmpEnvPath, mergedEnv); err != nil {
		resp.Errors = append(resp.Errors, err.Error())
		return resp
	}
	loadedEnv, _ := manifest.LoadEnvFile(tmpEnvPath)

	simInst := &InstanceSpec{
		AppDir:      inst.AppDir,
		AppID:       inst.AppID,
		Manifest:    inst.Manifest,
		InstanceID:  inst.InstanceID,
		EnvPath:     tmpEnvPath,
		ComposePath: inst.ComposePath,
		Env:         loadedEnv,
		Project:     inst.Project,
	}

	myNames := make(map[string]bool)
	for _, cname := range inst.ContainerNames() {
		myNames[cname] = true
	}
	containers, err := m.inspectAllContainers(ctx)
	if err != nil {
		resp.Errors = append(resp.Errors, fmt.Sprintf("检查节点容器状态失败: %v", err))
		return resp
	}
	report := m.inspectInstancePreflight(ctx, simInst, myNames, containers, req.StopConflicts, nil)
	resp.Instances = append(resp.Instances, report)
	resp.OK = len(resp.Errors) == 0 && report.OK
	return resp
}

// PreflightRollback inspects target snapshot integrity and lists instances to stop vs recreate.
func (m *Manager) PreflightRollback(ctx context.Context, appID string, req protocol.RollbackRequest) protocol.RollbackPreflightResponse {
	resp := protocol.RollbackPreflightResponse{
		OK:                false,
		Revision:          req.Revision,
		RecreateInstances: []string{},
		StopInstances:     []string{},
		Instances:         []protocol.PreflightInstanceReport{},
	}

	if err := manifest.ValidateAppID(appID); err != nil {
		resp.Errors = append(resp.Errors, err.Error())
		return resp
	}
	if strings.TrimSpace(req.Revision) == "" || strings.Contains(req.Revision, "..") || strings.Contains(req.Revision, "/") {
		resp.Errors = append(resp.Errors, fmt.Sprintf("invalid revision tag %q", req.Revision))
		return resp
	}

	appDir := filepath.Join(m.AppsRoot, appID)
	srcDir := filepath.Join(appDir, ".revisions", req.Revision)
	if _, err := os.Stat(srcDir); err != nil {
		resp.Errors = append(resp.Errors, fmt.Sprintf("快照 %q 不存在", req.Revision))
		return resp
	}

	sm, err := manifest.LoadServiceYAML(filepath.Join(srcDir, "service.yaml"))
	if err != nil {
		resp.Errors = append(resp.Errors, fmt.Sprintf("快照缺少有效 service.yaml: %v", err))
		return resp
	}
	if sm.ID == "" {
		sm.ID = appID
	}
	srcComposePath := filepath.Join(srcDir, "compose.yaml")
	if _, err := os.Stat(srcComposePath); err != nil {
		resp.Errors = append(resp.Errors, fmt.Sprintf("快照缺少 compose.yaml: %v", err))
		return resp
	}

	targetInsts, err := m.loadInstances(srcDir, sm)
	if err != nil {
		resp.Errors = append(resp.Errors, fmt.Sprintf("读取快照实例配置失败: %v", err))
		return resp
	}
	if len(targetInsts) == 0 {
		resp.Errors = append(resp.Errors, fmt.Sprintf("快照 %q 不包含任何实例配置", req.Revision))
		return resp
	}

	targetSet := make(map[string]bool, len(targetInsts))
	targetPortOwners := make(map[string][]string)
	for _, inst := range targetInsts {
		inst.AppDir = appDir
		inst.ComposePath = srcComposePath
		targetSet[inst.InstanceID] = true
		resp.RecreateInstances = append(resp.RecreateInstances, inst.InstanceID)
		if p := strings.TrimSpace(inst.Port()); p != "" {
			targetPortOwners[p] = append(targetPortOwners[p], inst.InstanceID)
		}
	}

	var removedInsts []*InstanceSpec
	if curSM, err := manifest.LoadServiceYAML(filepath.Join(appDir, "service.yaml")); err == nil {
		if curInsts, err := m.loadInstances(appDir, curSM); err == nil {
			for _, inst := range curInsts {
				if !targetSet[inst.InstanceID] {
					resp.StopInstances = append(resp.StopInstances, inst.InstanceID)
					removedInsts = append(removedInsts, inst)
				}
			}
		}
	}
	sort.Slice(resp.StopInstances, func(i, j int) bool {
		ni, ei := strconv.Atoi(resp.StopInstances[i])
		nj, ej := strconv.Atoi(resp.StopInstances[j])
		if ei == nil && ej == nil {
			return ni < nj
		}
		return resp.StopInstances[i] < resp.StopInstances[j]
	})

	containers, err := m.inspectAllContainers(ctx)
	if err != nil {
		resp.Errors = append(resp.Errors, fmt.Sprintf("检查节点容器状态失败: %v", err))
		return resp
	}

	// Simulate rollback execution order:
	// 1. Stop and remove extra instances not present in target snapshot, freeing their ports.
	// 2. Recreate retained/target instances sequentially in loadInstances order,
	//    only excluding each instance's own container names at its step so port swaps or
	//    conflicts with not-yet-recreated retained instances are caught before touching disk.
	simContainers := make(map[string]types.ContainerJSON, len(containers))
	for cname, info := range containers {
		simContainers[cname] = info
	}
	freedPorts := make(map[string]bool)
	for _, inst := range removedInsts {
		for _, cname := range inst.ContainerNames() {
			if prev, exists := simContainers[cname]; exists {
				if isContainerActive(prev) {
					for _, p := range containerOwnedPorts(prev) {
						freedPorts[p] = true
					}
				}
				delete(simContainers, cname)
			}
		}
	}

	allOK := true
	for _, inst := range targetInsts {
		myNames := make(map[string]bool)
		for _, cname := range inst.ContainerNames() {
			myNames[cname] = true
		}
		report := m.inspectInstancePreflight(ctx, inst, myNames, simContainers, false, freedPorts)
		if p := strings.TrimSpace(inst.Port()); p != "" && len(targetPortOwners[p]) > 1 {
			alreadyReported := false
			for _, msg := range report.Errors {
				if strings.Contains(msg, p) {
					alreadyReported = true
					break
				}
			}
			if !alreadyReported {
				report.Errors = append(report.Errors, fmt.Sprintf("快照内多实例端口 %s 冲突", p))
				report.OK = false
			}
		}
		if report.OK {
			for _, cname := range inst.ContainerNames() {
				if prev, exists := simContainers[cname]; exists {
					if isContainerActive(prev) {
						for _, oldPort := range containerOwnedPorts(prev) {
							freedPorts[oldPort] = true
						}
					}
					delete(simContainers, cname)
				}
			}
			newPort := strings.TrimSpace(inst.Port())
			if newPort != "" {
				delete(freedPorts, newPort)
			}
			simContainers[inst.PrimaryContainer()] = types.ContainerJSON{
				ContainerJSONBase: &types.ContainerJSONBase{
					Name: "/" + inst.PrimaryContainer(),
					State: &types.ContainerState{
						Status:  "running",
						Running: true,
					},
				},
				Config: &container.Config{
					Labels: map[string]string{
						"alcorops.managed":     "true",
						"alcorops.app.id":      inst.AppID,
						"alcorops.instance.id": inst.InstanceID,
						"alcorops.port":        newPort,
						"alcorops.devices":     strings.TrimSpace(inst.Devices()),
					},
				},
			}
		} else {
			allOK = false
		}
		resp.Instances = append(resp.Instances, report)
	}
	resp.OK = len(resp.Errors) == 0 && allOK
	return resp
}
