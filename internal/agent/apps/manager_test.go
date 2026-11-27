package apps

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"

	"github.com/alcorops/alcorops/internal/agent/accel"
	"github.com/alcorops/alcorops/internal/shared/manifest"
	"github.com/alcorops/alcorops/internal/shared/protocol"
)

func TestDiscoverAppsConfigTPSyncAndRollback(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	modelsRoot := filepath.Join(root, "models")
	appDir := filepath.Join(appsRoot, "vllm-demo")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(modelsRoot, "Qwen-Demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Simulate macOS AppleDouble junk file that must be ignored
	if err := os.WriteFile(filepath.Join(appsRoot, "._vllm-demo"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}

	serviceYAML := `
schema_version: 1
id: vllm-demo
name: Qwen Demo (vLLM)
category: llm
runtime: vllm
topology: single
multi_instance: true
accelerator:
  type: dcu
  allocation: env
network:
  mode: host
  port_env: SVC_PORT
  health_path: /health
containers:
  - suffix: ""
    compose_service: app
    role: primary
configurable_envs:
  - { key: SVC_VERSION, label: Version, type: string }
  - { key: SVC_DEVICES, label: Cards, type: devices }
  - { key: SVC_TP_SIZE, label: TP, type: int }
`
	if err := os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte(serviceYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte("services:\n  app:\n    image: test:1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env1 := `COMPOSE_PROJECT_NAME=vllm-demo-1
SVC_INSTANCE_ID=1
SVC_VERSION=1.0
SVC_IMAGE=local/vllm:1.0
SVC_PORT=8000
SVC_DEVICES=0,1
SVC_TP_SIZE=2
SVC_API_KEY=secret-token-123
SVC_RESTART_POLICY=unless-stopped
`
	if err := os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte(env1), 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(appsRoot, modelsRoot, nil, accel.NewNoopProber())
	ctx := context.Background()

	discovered, err := mgr.DiscoverApps(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(discovered) != 1 || discovered[0].ID != "vllm-demo" {
		t.Fatalf("unexpected discovered apps: %+v", discovered)
	}
	if discovered[0].Instances[0].EnvMasked["SVC_API_KEY"] != "***" {
		t.Fatalf("expected masked API key, got %q", discovered[0].Instances[0].EnvMasked["SVC_API_KEY"])
	}

	// Update SVC_DEVICES to 4 cards with snapshot=true -> should auto-sync SVC_TP_SIZE=4
	resp, err := mgr.UpdateConfig(ctx, "vllm-demo", "1", protocol.UpdateConfigRequest{
		Updates:  map[string]string{"SVC_DEVICES": "2, 3, 4, 5", "SVC_VERSION": "2.0"},
		Snapshot: true,
		Apply:    false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.SnapshotTag == "" {
		t.Fatal("expected snapshot tag")
	}
	if resp.EnvMasked["SVC_DEVICES"] != "2,3,4,5" || resp.EnvMasked["SVC_TP_SIZE"] != "4" {
		t.Fatalf("expected auto-synced TP=4 and normalized devices, got %+v", resp.EnvMasked)
	}

	// Reject non-whitelisted key
	if _, err := mgr.UpdateConfig(ctx, "vllm-demo", "1", protocol.UpdateConfigRequest{
		Updates: map[string]string{"UNSAFE_RANDOM_KEY": "bad"},
	}); err == nil {
		t.Fatal("expected whitelist error for unknown key")
	}

	// Rollback to saved snapshot
	revs, err := mgr.ListRevisions("vllm-demo")
	if err != nil || len(revs) != 1 {
		t.Fatalf("expected 1 revision, got %d (err=%v)", len(revs), err)
	}
	rbResp, err := mgr.Rollback(ctx, "vllm-demo", protocol.RollbackRequest{Revision: revs[0].Tag})
	if err != nil || !rbResp.OK {
		t.Fatalf("rollback failed: %v", err)
	}
	restoredEnv, err := manifest.LoadEnvFile(filepath.Join(appDir, "instances", "1.env"))
	if err != nil {
		t.Fatal(err)
	}
	if restoredEnv["SVC_DEVICES"] != "0,1" || restoredEnv["SVC_TP_SIZE"] != "2" || restoredEnv["SVC_VERSION"] != "1.0" {
		t.Fatalf("unexpected restored env: %+v", restoredEnv)
	}

	models, err := mgr.ListModels()
	if err != nil || len(models) != 1 || models[0].Name != "Qwen-Demo" {
		t.Fatalf("unexpected models: %+v (err=%v)", models, err)
	}
}

func TestUpdateAppSettingsMultiInstanceValidation(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	appDir := filepath.Join(appsRoot, "bge-m3")
	if err := os.MkdirAll(filepath.Join(appDir, "instances"), 0o755); err != nil {
		t.Fatal(err)
	}

	serviceYAML := `# Primary embedding service
schema_version: 1
id: bge-m3
name: BGE-M3
category: embedding
runtime: vllm
topology: single
multi_instance: false
network:
  mode: bridge
  port_env: SVC_PORT
`
	if err := os.WriteFile(filepath.Join(appDir, "service.yaml"), []byte(serviceYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "instances", "1.env"), []byte("COMPOSE_PROJECT_NAME=bge-m3\nSVC_INSTANCE_ID=1\nSVC_PORT=8001\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Missing ${COMPOSE_PROJECT_NAME} / hardcoded container_name -> rejected
	badCompose := `services:
  app:
    image: test:1
    container_name: bge-m3-fixed
    ports:
      - "${SVC_PORT}:8000"
`
	if err := os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(badCompose), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(appsRoot, filepath.Join(root, "models"), nil, accel.NewNoopProber())
	ctx := context.Background()
	tr := true
	if _, err := mgr.UpdateAppSettings(ctx, "bge-m3", protocol.UpdateAppSettingsRequest{MultiInstance: &tr}); err == nil {
		t.Fatal("expected rejection for unparameterized compose.yaml")
	}

	// 2. Missing ${SVC_PORT} -> rejected
	noPortCompose := `services:
  app:
    image: test:1
    container_name: ${COMPOSE_PROJECT_NAME}
    ports:
      - "8001:8000"
`
	if err := os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(noPortCompose), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.UpdateAppSettings(ctx, "bge-m3", protocol.UpdateAppSettingsRequest{MultiInstance: &tr}); err == nil {
		t.Fatal("expected rejection when SVC_PORT is hardcoded")
	}

	// 3. Valid parameterized compose.yaml -> succeeds and preserves comment
	goodCompose := `services:
  app:
    image: test:1
    container_name: ${COMPOSE_PROJECT_NAME}
    ports:
      - "${SVC_PORT}:8000"
`
	if err := os.WriteFile(filepath.Join(appDir, "compose.yaml"), []byte(goodCompose), 0o644); err != nil {
		t.Fatal(err)
	}
	resp, err := mgr.UpdateAppSettings(ctx, "bge-m3", protocol.UpdateAppSettingsRequest{MultiInstance: &tr})
	if err != nil || !resp.MultiInstance {
		t.Fatalf("expected multi_instance=true to succeed, got resp=%+v err=%v", resp, err)
	}
	updatedRaw, err := os.ReadFile(filepath.Join(appDir, "service.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(updatedRaw), "# Primary embedding service") {
		t.Fatalf("expected YAML comment preserved, got:\n%s", string(updatedRaw))
	}

	// 4. Cannot disable multi_instance when >1 instances exist
	if err := os.WriteFile(filepath.Join(appDir, "instances", "2.env"), []byte("COMPOSE_PROJECT_NAME=bge-m3-2\nSVC_INSTANCE_ID=2\nSVC_PORT=8002\nSVC_RESTART_POLICY=unless-stopped\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fl := false
	if _, err := mgr.UpdateAppSettings(ctx, "bge-m3", protocol.UpdateAppSettingsRequest{MultiInstance: &fl}); err == nil {
		t.Fatal("expected error disabling multi_instance while 2 instances exist")
	}
}

func TestResolveCardConflictsAndLegacyProtection(t *testing.T) {
	inst := &InstanceSpec{
		AppID:      "new-llm",
		InstanceID: "1",
		Project:    "new-llm-1",
		Manifest:   &manifest.ServiceManifest{ID: "new-llm"},
		Env:        map[string]string{"SVC_DEVICES": "0,1"},
	}

	makeContainer := func(name string, managed bool, appID, instID, devices string) types.ContainerJSON {
		labels := map[string]string{
			"alcorops.devices": devices,
		}
		if managed {
			labels["alcorops.managed"] = "true"
			labels["alcorops.app.id"] = appID
			labels["alcorops.instance.id"] = instID
		}
		return types.ContainerJSON{
			ContainerJSONBase: &types.ContainerJSONBase{
				Name:  "/" + name,
				State: &types.ContainerState{Status: "running"},
			},
			Config: &container.Config{Labels: labels},
		}
	}

	// Case 1: Managed conflict with stopConflicts=false -> reports conflict, stops nothing
	managedMap := map[string]types.ContainerJSON{
		"bge-m3": makeContainer("bge-m3", true, "bge-m3", "1", "0"),
	}
	stoppedCalls := 0
	conflicts, stopped, err := resolveCardConflicts(
		context.Background(),
		inst,
		false,
		func(context.Context) (map[string]types.ContainerJSON, error) { return managedMap, nil },
		func(context.Context, string, string, protocol.ActionRequest) (protocol.ActionResponse, error) {
			stoppedCalls++
			return protocol.ActionResponse{OK: true}, nil
		},
	)
	if err != nil || len(conflicts) != 1 || len(stopped) != 0 || stoppedCalls != 0 {
		t.Fatalf("unexpected case 1: conflicts=%+v stopped=%v calls=%d err=%v", conflicts, stopped, stoppedCalls, err)
	}

	// Case 2: Managed conflict with stopConflicts=true -> stops managed instance
	conflicts, stopped, err = resolveCardConflicts(
		context.Background(),
		inst,
		true,
		func(context.Context) (map[string]types.ContainerJSON, error) { return managedMap, nil },
		func(_ context.Context, a, i string, _ protocol.ActionRequest) (protocol.ActionResponse, error) {
			stoppedCalls++
			if a != "bge-m3" || i != "1" {
				t.Fatalf("unexpected stop target %s#%s", a, i)
			}
			return protocol.ActionResponse{OK: true}, nil
		},
	)
	if err != nil || len(conflicts) != 1 || len(stopped) != 1 || stopped[0] != "bge-m3#1" || stoppedCalls != 1 {
		t.Fatalf("unexpected case 2: conflicts=%+v stopped=%v calls=%d err=%v", conflicts, stopped, stoppedCalls, err)
	}

	// Case 3: Mixed legacy + managed conflict with stopConflicts=true -> refuses and stops ZERO containers
	mixedMap := map[string]types.ContainerJSON{
		"bge-m3":         makeContainer("bge-m3", true, "bge-m3", "1", "0"),
		"legacy-asr-svc": makeContainer("legacy-asr-svc", false, "", "", "1"),
	}
	stoppedCalls = 0
	conflicts, stopped, err = resolveCardConflicts(
		context.Background(),
		inst,
		true,
		func(context.Context) (map[string]types.ContainerJSON, error) { return mixedMap, nil },
		func(context.Context, string, string, protocol.ActionRequest) (protocol.ActionResponse, error) {
			stoppedCalls++
			return protocol.ActionResponse{OK: true}, nil
		},
	)
	if err == nil || !strings.Contains(err.Error(), "legacy-asr-svc") || stoppedCalls != 0 || len(stopped) != 0 || len(conflicts) != 2 {
		t.Fatalf("expected legacy protection refusal with 0 stops, got err=%v calls=%d conflicts=%+v", err, stoppedCalls, conflicts)
	}
}

func TestDeployAppMultiInstanceAndAtomicCleanup(t *testing.T) {
	root := t.TempDir()
	appsRoot := filepath.Join(root, "apps")
	modelsRoot := filepath.Join(root, "models")
	modelDir := filepath.Join(modelsRoot, "Qwen-Test")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}

	serviceYAML := `schema_version: 1
id: qwen-test
name: Qwen Test
category: llm
runtime: vllm
topology: single
multi_instance: true
network:
  mode: host
  port_env: SVC_PORT
`
	composeYAML := `services:
  app:
    image: ${SVC_IMAGE}
    pull_policy: never
    container_name: ${COMPOSE_PROJECT_NAME}
    environment:
      PORT: "${SVC_PORT}"
`
	mgr := NewManager(appsRoot, modelsRoot, nil, accel.NewNoopProber())
	ctx := context.Background()

	// 1. Missing model dir should fail offline validation and atomically remove appDir
	_, err := mgr.DeployApp(ctx, protocol.DeployAppRequest{
		AppID:       "bad-app",
		AppName:     "Bad App",
		ServiceYAML: serviceYAML,
		ComposeYAML: composeYAML,
		Env: map[string]string{
			"SVC_IMAGE":          "local/test:1",
			"SVC_PORT":           "8100",
			"SVC_MODEL_HOST_DIR": filepath.Join(modelsRoot, "DoesNotExist"),
		},
	})
	if err == nil {
		t.Fatal("expected validation failure for missing SVC_MODEL_HOST_DIR")
	}
	if _, statErr := os.Stat(filepath.Join(appsRoot, "bad-app")); !os.IsNotExist(statErr) {
		t.Fatalf("expected atomic cleanup of failed deploy dir, stat err=%v", statErr)
	}

	// 2. Valid multi-instance deploy (requires docker compose CLI for config --quiet)
	if _, lookErr := exec.LookPath("docker"); lookErr != nil {
		t.Skip("docker CLI not installed; skipping compose config --quiet positive deploy test")
	}
	if out, cerr := exec.Command("docker", "compose", "version").CombinedOutput(); cerr != nil {
		t.Skipf("docker compose plugin unavailable (%s); skipping positive deploy test", strings.TrimSpace(string(out)))
	}

	resp, err := mgr.DeployApp(ctx, protocol.DeployAppRequest{
		AppID:       "qwen-test",
		AppName:     "Qwen Test",
		ServiceYAML: serviceYAML,
		ComposeYAML: composeYAML,
		Instances: []map[string]string{
			{
				"SVC_INSTANCE_ID":    "1",
				"SVC_IMAGE":          "local/test:1",
				"SVC_PORT":           "8101",
				"SVC_DEVICES":        "0,1",
				"SVC_TP_SIZE":        "2",
				"SVC_MODEL_HOST_DIR": modelDir,
			},
			{
				"SVC_INSTANCE_ID":    "2",
				"SVC_IMAGE":          "local/test:1",
				"SVC_PORT":           "8102",
				"SVC_DEVICES":        "2,3",
				"SVC_TP_SIZE":        "2",
				"SVC_MODEL_HOST_DIR": modelDir,
			},
		},
	})
	if err != nil || !resp.OK {
		t.Fatalf("expected multi-instance deploy to succeed, got resp=%+v err=%v", resp, err)
	}
	for _, p := range []string{
		filepath.Join(appsRoot, "qwen-test", "instances", "1.env"),
		filepath.Join(appsRoot, "qwen-test", "instances", "2.env"),
	} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("missing instance env %s: %v", p, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("expected 0600 mode on %s, got %o", p, info.Mode().Perm())
		}
	}
}

func TestStoppedContainerDrifted(t *testing.T) {
	inst := &InstanceSpec{
		AppID:      "sglang-demo",
		InstanceID: "1",
		Project:    "sglang-demo-1",
		Manifest:   &manifest.ServiceManifest{ID: "sglang-demo"},
		Env: map[string]string{
			"SVC_DEVICES": "2,3",
			"SVC_PORT":    "30010",
			"SVC_VERSION": "1.0.0",
			"SVC_IMAGE":   "local/sglang:1.0",
		},
	}

	makeStopped := func(managed bool, devices, port, ver, img string) *types.ContainerJSON {
		labels := map[string]string{
			"alcorops.devices":         devices,
			"alcorops.port":            port,
			"alcorops.service.version": ver,
		}
		if managed {
			labels["alcorops.managed"] = "true"
		}
		return &types.ContainerJSON{
			ContainerJSONBase: &types.ContainerJSONBase{
				State: &types.ContainerState{Status: "exited"},
			},
			Config: &container.Config{
				Image:  img,
				Labels: labels,
			},
		}
	}

	if stoppedContainerDrifted(inst, makeStopped(true, "2,3", "30010", "1.0.0", "local/sglang:1.0")) {
		t.Fatal("expected no drift when stopped container matches .env")
	}
	if !stoppedContainerDrifted(inst, makeStopped(true, "2,3,4,5", "30000", "1.0.0", "local/sglang:1.0")) {
		t.Fatal("expected drift when stopped managed container has old devices/port")
	}
	if !stoppedContainerDrifted(inst, makeStopped(true, "2,3", "30010", "1.0.0", "local/sglang:0.9")) {
		t.Fatal("expected drift when stopped managed container has old image")
	}
	if stoppedContainerDrifted(inst, makeStopped(false, "2,3,4,5", "30000", "1.0.0", "local/sglang:1.0")) {
		t.Fatal("expected legacy unmanaged container not to trigger managed drift recreate")
	}
}
