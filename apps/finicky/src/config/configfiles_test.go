package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBundleConfig_SkipsBabelWithoutNamedGroupsAndTransformsWithNamedGroups(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("CFFIXED_USER_HOME", tmpHome)
	_ = os.MkdirAll(filepath.Join(tmpHome, "Library", "Caches"), 0755)

	plistPath, err := filepath.Abs(filepath.Join("..", "..", "assets", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BUNDLE_PATH", plistPath)

	apiBytes, err := os.ReadFile("../assets/finickyConfigAPI.js")
	if err != nil {
		t.Fatalf("failed to read finickyConfigAPI.js: %v", err)
	}

	// 1. Config without named capture groups (fast esbuild-only path)
	plainCfg := filepath.Join(tmpHome, "plain.js")
	if err := os.WriteFile(plainCfg, []byte(`
export default {
  defaultBrowser: "Safari",
  handlers: [{ match: /^https:\/\/example\.com\/(foo|bar)/, browser: "Firefox" }]
};
`), 0644); err != nil {
		t.Fatal(err)
	}

	cfw1, err := NewConfigFileWatcher(plainCfg, "finickyConfig", make(chan struct{}, 1))
	if err != nil {
		t.Fatal(err)
	}
	defer cfw1.TearDown()
	bp1, _, err := cfw1.BundleConfig()
	if err != nil {
		t.Fatalf("plain BundleConfig failed: %v", err)
	}
	if _, err := New(apiBytes, "finickyConfig", bp1); err != nil {
		t.Fatalf("plain VM setup failed: %v", err)
	}

	// 2. Config with ES2018 named capture group (must still invoke Babel transform)
	namedCfg := filepath.Join(tmpHome, "named.js")
	if err := os.WriteFile(namedCfg, []byte(`
export default {
  defaultBrowser: "Safari",
  handlers: [{ match: /^https:\/\/(?<subdomain>[^.]+)\.example\.com\//, browser: "Firefox" }]
};
`), 0644); err != nil {
		t.Fatal(err)
	}

	cfw2, err := NewConfigFileWatcher(namedCfg, "finickyConfig", make(chan struct{}, 1))
	if err != nil {
		t.Fatal(err)
	}
	defer cfw2.TearDown()
	bp2, _, err := cfw2.BundleConfig()
	if err != nil {
		t.Fatalf("named-group BundleConfig failed: %v", err)
	}
	if _, err := New(apiBytes, "finickyConfig", bp2); err != nil {
		t.Fatalf("named-group VM setup failed: %v", err)
	}
}
