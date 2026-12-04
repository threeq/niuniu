package dsh

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/sceneenv"
)

func writeBridgeSource(t *testing.T, dir string) string {
	t.Helper()
	src := filepath.Join(dir, "dsh-bridge")
	if err := os.MkdirAll(filepath.Join(src, "src"), 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"package.json":         `{"name":"niuniu-dsh-bridge","type":"module","main":"src/index.ts"}`,
		"tsconfig.json":        `{"compilerOptions":{"strict":true}}`,
		"src/index.ts":         "export const name = 'niuniu-dsh-bridge'\n",
		"src/fallback.ts":      "export const value = 1\n",
		"src/fallback.test.ts": "this must not be copied\n",
		"pnpm-lock.yaml":       "lockfileVersion: '9.0'\n",
	}
	for name, body := range files {
		path := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(src, "node_modules", "dep"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "node_modules", "dep", "index.js"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return src
}

func TestGenerateHomeInstallsBridgeIntoProfile(t *testing.T) {
	dir := t.TempDir()
	src := writeBridgeSource(t, dir)
	paths, err := GenerateHome(HomeOptions{
		WorkspaceID: 7,
		BaseDir:     dir,
		BridgePath:  src,
		Providers:   []sceneenv.DSHProvider{testProvider(12)},
		Fallback:    []string{"niuniu-p12"},
	})
	if err != nil {
		t.Fatal(err)
	}

	profile := filepath.Join(paths.Home, "profiles", "acp")
	entry := filepath.Join(profile, bridgePackageName, "src", "index.ts")
	if _, err := os.Stat(entry); err != nil {
		t.Fatalf("bridge entry not copied to profile: %v", err)
	}
	for _, excluded := range []string{
		filepath.Join(profile, bridgePackageName, "node_modules"),
		filepath.Join(profile, bridgePackageName, "src", "fallback.test.ts"),
		filepath.Join(profile, bridgePackageName, "pnpm-lock.yaml"),
	} {
		if _, err := os.Stat(excluded); !os.IsNotExist(err) {
			t.Errorf("bridge copy should exclude %s", excluded)
		}
	}

	raw, err := os.ReadFile(filepath.Join(profile, bridgeProfilePatchFile))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "id: "+bridgePackageName) || !strings.Contains(text, "./"+bridgePackageName+"/src/index.ts") {
		t.Fatalf("profile patch does not register bridge:\n%s", text)
	}
}

func TestInstallBridgeIsIdempotentAndPreservesExistingPatch(t *testing.T) {
	dir := t.TempDir()
	src := writeBridgeSource(t, dir)
	profile := filepath.Join(dir, "profile")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		t.Fatal(err)
	}
	existing := "# user layer\n- id: some-existing-row\n  config:\n    enabled: true\n"
	if err := os.WriteFile(filepath.Join(profile, bridgeProfilePatchFile), []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}

	first, err := InstallBridge(src, profile)
	if err != nil {
		t.Fatal(err)
	}
	second, err := InstallBridge(src, profile)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("entry path changed: %q vs %q", first, second)
	}

	raw, err := os.ReadFile(filepath.Join(profile, bridgeProfilePatchFile))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "some-existing-row") {
		t.Fatalf("existing patch entry was lost:\n%s", text)
	}
	if strings.Count(text, "id: "+bridgePackageName) != 1 {
		t.Fatalf("bridge registered %d times:\n%s", strings.Count(text, "id: "+bridgePackageName), text)
	}
}

func TestInstallBridgeMissingSourceIsNotFatal(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "profile")
	entry, err := InstallBridge(filepath.Join(t.TempDir(), "does-not-exist"), profile)
	if err != nil {
		t.Fatal(err)
	}
	if entry != "" {
		t.Fatalf("expected no entry for missing source, got %q", entry)
	}
}

func TestFindBridgeSourceFromNestedDir(t *testing.T) {
	root := t.TempDir()
	src := writeBridgeSource(t, root)
	nested := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	got := findBridgeSourceFrom(nested)
	if got != src {
		t.Fatalf("findBridgeSourceFrom(%s) = %q, want %q", nested, got, src)
	}
}
