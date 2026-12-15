package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadConfigMaxIterations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "agent.json")
	content := `{
  "provider": {"name": "openai", "baseURL": "https://example.com/v1", "model": "m"},
  "maxIterations": 24
}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if cfg.MaxIterations != 24 {
		t.Errorf("MaxIterations = %d, 期望 24", cfg.MaxIterations)
	}

	// 未配置时应为 0，交给框架默认值
	empty := filepath.Join(dir, "empty.json")
	os.WriteFile(empty, []byte(`{"provider": {"name": "openai"}}`), 0o644)
	cfg2, err := LoadConfig(empty)
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.MaxIterations != 0 {
		t.Errorf("未配置时 MaxIterations 应为 0，实际 %d", cfg2.MaxIterations)
	}
}
