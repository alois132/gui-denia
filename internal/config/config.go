// Package config 负责持久化配置（模型地址/Key/默认参数）。
//
// 优先级：命令行 flag > 环境变量 > 配置文件 > 内置默认值。
// 配置文件默认在 ~/.config/denia/config.json，权限 0600。
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Config 是落盘的配置。字段全部可选，缺省走默认值。
type Config struct {
	BaseURL    string `json:"base_url,omitempty"`
	APIKey     string `json:"api_key,omitempty"`
	Model      string `json:"model,omitempty"`
	Host       string `json:"host,omitempty"`
	Helper     string `json:"helper,omitempty"`
	DataDir    string `json:"data_dir,omitempty"`
	Addr       string `json:"addr,omitempty"`
	LogFile    string `json:"log_file,omitempty"`
	MCPServers string `json:"mcp_config,omitempty"`
	DryRun     bool   `json:"dry_run,omitempty"`
}

// DefaultPath 返回默认配置文件路径（XDG 风格，方便手改）。
func DefaultPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "denia", "config.json")
}

// Load 读取配置；文件不存在时返回空配置和 os.ErrNotExist 之外的 nil。
func Load(path string) (Config, bool, error) {
	var cfg Config
	if path == "" {
		return cfg, false, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, false, nil
		}
		return cfg, false, err
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return cfg, true, fmt.Errorf("配置文件 %s 解析失败: %w", path, err)
	}
	return cfg, true, nil
}

// Save 以 0600 权限写入配置（先写临时文件再 rename）。
func Save(path string, cfg Config) error {
	if path == "" {
		return fmt.Errorf("没有可用的配置路径")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
