package dsh

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"
)

// bridgePackageName is both the copied directory name and the loader entry id.
const bridgePackageName = "niuniu-dsh-bridge"

// bridgeProfilePatchFile is the DSH user patch layer inside a profile dir.
const bridgeProfilePatchFile = "cordis.patch.yml"

// BridgeSourceEnv optionally points at the dsh-bridge package directory.
const BridgeSourceEnv = "NIUNIU_DSH_BRIDGE_SRC"

// FindBridgeSource locates the dsh-bridge package when the caller did not pass
// HomeOptions.BridgePath. It checks the explicit env override, the working
// directory tree, the compiled binary's directory, and the source location
// (for `go run`). Returns "" when no package is available; the caller then
// generates a bridge-less home rather than failing startup.
func FindBridgeSource() string {
	if explicit := strings.TrimSpace(os.Getenv(BridgeSourceEnv)); explicit != "" {
		if isBridgeDir(explicit) {
			return explicit
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		if found := findBridgeSourceFrom(cwd); found != "" {
			return found
		}
	}
	if exe, err := os.Executable(); err == nil {
		if found := findBridgeSourceFrom(filepath.Dir(exe)); found != "" {
			return found
		}
	}
	if _, file, _, ok := runtime.Caller(0); ok {
		// .../server/internal/agentbackend/dsh/bridge.go -> repository root
		root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
		candidate := filepath.Join(root, "dsh-bridge")
		if isBridgeDir(candidate) {
			return candidate
		}
	}
	return ""
}

func findBridgeSourceFrom(start string) string {
	dir, err := filepath.Abs(start)
	if err != nil {
		return ""
	}
	for depth := 0; depth < 8; depth++ {
		candidate := filepath.Join(dir, "dsh-bridge")
		if isBridgeDir(candidate) {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func isBridgeDir(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "src", "index.ts"))
	return err == nil && !info.IsDir()
}

// InstallBridge copies the niuniu-dsh-bridge plugin source into a DSH profile
// and registers it in that profile's cordis.patch.yml. The returned path is the
// plugin entry module the loader mounts.
//
// A missing source is not an error: the host then runs DSH without the bridge
// (usage is marked estimated and fallback is unavailable), which the design
// explicitly allows. A source that exists but cannot be copied is an error so
// the caller does not start a half-configured profile.
func InstallBridge(source, profileDir string) (string, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return "", nil
	}
	info, err := os.Stat(source)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("dsh: inspect bridge source %s: %w", source, err)
	}

	// Accept either the package directory or its entry file.
	sourceDir := source
	if !info.IsDir() {
		sourceDir = filepath.Dir(source)
	}
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return "", fmt.Errorf("dsh: create profile dir %s: %w", profileDir, err)
	}

	dest := filepath.Join(profileDir, bridgePackageName)
	if err := os.RemoveAll(dest); err != nil {
		return "", fmt.Errorf("dsh: reset bridge dir %s: %w", dest, err)
	}
	if err := copyBridgeTree(sourceDir, dest); err != nil {
		return "", fmt.Errorf("dsh: install bridge from %s: %w", sourceDir, err)
	}

	entry := filepath.Join(dest, "src", "index.ts")
	specifier := "./" + bridgePackageName + "/src/index.ts"
	if _, err := os.Stat(entry); err != nil {
		entry = filepath.Join(dest, "index.ts")
		specifier = "./" + bridgePackageName + "/index.ts"
		if _, err := os.Stat(entry); err != nil {
			return "", fmt.Errorf("dsh: bridge entry index.ts not found under %s", dest)
		}
	}
	absEntry, err := filepath.Abs(entry)
	if err != nil {
		return "", fmt.Errorf("dsh: resolve bridge entry %s: %w", entry, err)
	}
	if err := registerBridgeProfileEntry(filepath.Join(profileDir, bridgeProfilePatchFile), specifier); err != nil {
		return "", err
	}
	return absEntry, nil
}

// copyBridgeTree copies the bridge package without tests, dependencies or VCS
// metadata. DSH only imports index.ts and its local fallback.ts, so the copy is
// deliberately small and contains no secrets.
func copyBridgeTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dst, 0o700)
		}
		name := entry.Name()
		if entry.IsDir() {
			switch name {
			case "node_modules", ".git", "dist", "coverage":
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o700)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if strings.HasSuffix(name, ".test.ts") || name == "pnpm-lock.yaml" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
			return err
		}
		return os.WriteFile(out, raw, 0o600)
	})
}

// registerBridgeProfileEntry appends one insert patch for the bridge to the
// profile user layer. Existing entries are preserved, and a regenerated home
// does not add the plugin twice.
func registerBridgeProfileEntry(patchPath, entrySpecifier string) error {
	var patches []map[string]any
	if raw, err := os.ReadFile(patchPath); err == nil {
		trimmed := strings.TrimSpace(string(raw))
		if trimmed != "" && trimmed != "[]" {
			if err := yaml.Unmarshal(raw, &patches); err != nil {
				return fmt.Errorf("dsh: parse %s: %w", patchPath, err)
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("dsh: read %s: %w", patchPath, err)
	}

	for _, patch := range patches {
		if bridgeInsertPresent(patch, entrySpecifier) {
			return nil
		}
	}

	patches = append(patches, map[string]any{
		"insert": []any{
			map[string]any{
				"id":   bridgePackageName,
				"name": entrySpecifier,
			},
		},
	})
	raw, err := yaml.Marshal(patches)
	if err != nil {
		return fmt.Errorf("dsh: render %s: %w", patchPath, err)
	}
	header := "# Generated by niuniu — loads the niuniu-dsh-bridge fallback plugin.\n"
	if err := os.WriteFile(patchPath, append([]byte(header), raw...), 0o600); err != nil {
		return fmt.Errorf("dsh: write %s: %w", patchPath, err)
	}
	return nil
}

func bridgeInsertPresent(patch map[string]any, entrySpecifier string) bool {
	insert, ok := patch["insert"].([]any)
	if !ok {
		return false
	}
	for _, item := range insert {
		entry, ok := item.(map[string]any)
		if !ok || entry["id"] != bridgePackageName {
			continue
		}
		if name, _ := entry["name"].(string); name == entrySpecifier {
			return true
		}
	}
	return false
}
