package manifest

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

var sensitiveSubstrings = []string{"KEY", "SECRET", "PASS", "TOKEN"}

// IsSensitiveKey returns true if an environment variable name likely holds a secret.
func IsSensitiveKey(key string) bool {
	upper := strings.ToUpper(key)
	for _, s := range sensitiveSubstrings {
		if strings.Contains(upper, s) {
			return true
		}
	}
	return false
}

// MaskEnv returns a copy of env with non-empty sensitive values replaced by "***".
func MaskEnv(env map[string]string) map[string]string {
	return MaskEnvKeys(env, nil)
}

// MaskEnvFor masks like MaskEnv and also masks credential keys declared by the manifest.
func MaskEnvFor(env map[string]string, sm *ServiceManifest) map[string]string {
	return MaskEnvKeys(env, sm.SecretEnvKeys())
}

// MaskEnvKeys masks like MaskEnv and also masks the given extra keys.
func MaskEnvKeys(env map[string]string, extra []string) map[string]string {
	out := make(map[string]string, len(env))
	for k, v := range env {
		if v != "" && (IsSensitiveKey(k) || slices.Contains(extra, k)) {
			out[k] = "***"
		} else {
			out[k] = v
		}
	}
	return out
}

// ParseEnv parses dotenv content into a key-value map.
func ParseEnv(content string) map[string]string {
	env := make(map[string]string)
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if k != "" {
			env[k] = v
		}
	}
	return env
}

// LoadEnvFile reads and parses a dotenv file. Returns empty map if missing.
func LoadEnvFile(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	return ParseEnv(string(data)), nil
}

func formatEnvValue(val string) string {
	if strings.ContainsAny(val, " \t#") {
		escaped := strings.ReplaceAll(val, `"`, `\"`)
		return `"` + escaped + `"`
	}
	return val
}

// UpdateEnvFile updates or appends keys in a dotenv file while preserving comments,
// blank lines, and ordering, writing atomically with 0600 permissions.
func UpdateEnvFile(path string, updates map[string]string) error {
	var lines []string
	if data, err := os.ReadFile(path); err == nil {
		text := strings.TrimRight(string(data), "\r\n")
		if text != "" {
			lines = strings.Split(text, "\n")
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	seen := make(map[string]bool, len(updates))
	out := make([]string, 0, len(lines)+len(updates))
	for _, raw := range lines {
		stripped := strings.TrimSpace(raw)
		if stripped != "" && !strings.HasPrefix(stripped, "#") {
			candidate := stripped
			exportPrefix := ""
			if strings.HasPrefix(candidate, "export ") {
				exportPrefix = "export "
				candidate = strings.TrimSpace(strings.TrimPrefix(candidate, "export "))
			}
			if k, _, ok := strings.Cut(candidate, "="); ok {
				key := strings.TrimSpace(k)
				if val, exists := updates[key]; exists {
					out = append(out, fmt.Sprintf("%s%s=%s", exportPrefix, key, formatEnvValue(val)))
					seen[key] = true
					continue
				}
			}
		}
		out = append(out, strings.TrimRight(raw, "\r"))
	}

	// Deterministic append order for newly added keys.
	addedKeys := make([]string, 0, len(updates))
	for k := range updates {
		if !seen[k] {
			addedKeys = append(addedKeys, k)
		}
	}
	sort.Strings(addedKeys)
	for _, k := range addedKeys {
		out = append(out, fmt.Sprintf("%s=%s", k, formatEnvValue(updates[k])))
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	content := strings.Join(out, "\n") + "\n"
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, []byte(content), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Chmod(path, 0o600)
}

// ParseDeviceList extracts valid non-negative integer card indices from a comma-separated string.
func ParseDeviceList(raw string) []int {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []int
	seen := make(map[int]bool)
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// NormalizeDevices cleans whitespace from a comma-separated device list.
func NormalizeDevices(raw string) string {
	var parts []string
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ",")
}
