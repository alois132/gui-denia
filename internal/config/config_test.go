package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadMissingFile(t *testing.T) {
	cfg, found, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if err != nil {
		t.Fatalf("缺失文件不该报错: %v", err)
	}
	if found || cfg.Model != "" {
		t.Fatalf("应该是空配置: %+v found=%v", cfg, found)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "config.json")

	want := Config{
		BaseURL: "https://example.com/v1",
		APIKey:  "sk-test",
		Model:   "hy4-flash",
		Host:    "macos",
	}
	if err := Save(p, want); err != nil {
		t.Fatal(err)
	}

	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("权限应为 0600，实际 %v", st.Mode().Perm())
	}

	got, found, err := Load(p)
	if err != nil || !found {
		t.Fatalf("load: %v found=%v", err, found)
	}
	if got != want {
		t.Fatalf("往返不一致: %+v", got)
	}
}
