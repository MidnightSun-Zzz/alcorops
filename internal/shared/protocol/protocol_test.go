package protocol

import (
	"testing"

	"github.com/alcorops/alcorops/internal/shared/manifest"
)

func TestMaskAppsSecretEnvCoversLegacyAgents(t *testing.T) {
	apps := []AppSummary{{
		ID:  "custom",
		API: manifest.APISpec{APIKeyEnv: "MODEL_ACCESS"},
		Instances: []InstanceSummary{{
			InstanceID: "1",
			EnvMasked:  map[string]string{"MODEL_ACCESS": "sk-live", "SVC_PORT": "8000"},
		}},
	}}
	MaskAppsSecretEnv(apps)
	env := apps[0].Instances[0].EnvMasked
	if env["MODEL_ACCESS"] != "***" || env["SVC_PORT"] != "8000" {
		t.Fatalf("unexpected env: %v", env)
	}
}
