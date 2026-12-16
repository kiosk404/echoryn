package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// ConfigDirEnv overrides the manifest directory for all callers.
const ConfigDirEnv = "ECHORYN_CONFIG_DIR"

// ResolveConfigDir turns the (possibly empty or relative) --config-dir value
// into an absolute directory that actually contains base.yaml.
//
// An explicit value (flag or $ECHORYN_CONFIG_DIR) must be correct — a typo is a
// startup error rather than a silent fallback (P5: fail loudly). When neither is
// set, the directory is auto-discovered in this order:
//
//  1. <dir of the executable>/conf     (installed layout)
//  2. <dir of the executable>/../conf  (bin/ + conf/ layout)
//  3. <working directory>/conf         (go run / source checkout)
func ResolveConfigDir(explicit string) (string, error) {
	for _, candidate := range []struct {
		source string
		dir    string
	}{
		{ConfigDirEnv, os.Getenv(ConfigDirEnv)},
		{"--config-dir", explicit},
	} {
		if candidate.dir == "" {
			continue
		}
		abs, err := filepath.Abs(candidate.dir)
		if err != nil {
			return "", fmt.Errorf("config: resolve %s=%q: %w", candidate.source, candidate.dir, err)
		}
		if !hasBaseManifest(abs) {
			return "", fmt.Errorf("config: %s=%s does not contain base.yaml", candidate.source, abs)
		}
		return abs, nil
	}

	var tried []string
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		tried = append(tried,
			filepath.Join(exeDir, "conf"),
			filepath.Join(exeDir, "..", "conf"),
		)
	}
	if cwd, err := os.Getwd(); err == nil {
		tried = append(tried, filepath.Join(cwd, "conf"))
	}

	for _, dir := range tried {
		abs, err := filepath.Abs(dir)
		if err != nil {
			continue
		}
		if hasBaseManifest(abs) {
			return abs, nil
		}
	}

	return "", fmt.Errorf("config: base.yaml not found (tried %v); set --config-dir or %s", tried, ConfigDirEnv)
}

// hasBaseManifest reports whether dir contains a regular base.yaml file.
func hasBaseManifest(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "base.yaml"))
	return err == nil && !info.IsDir()
}
