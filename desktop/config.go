package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/plugin"
)

const (
	secretServiceName  = "Aporis"
	apiKeySecretKey    = "openai_api_key"
	webSearchSecretKey = "web_search_api_key"

	defaultProviderMode  = "mock"
	defaultOpenAIBaseURL = "https://api.openai.com/v1"
	defaultOllamaBaseURL = "http://127.0.0.1:11434/v1"
	defaultModel         = "gpt-4o"
	defaultVisionMode    = "yes"
	defaultPackID        = "ladder"
)

// SecretStore 抽象系统凭据存储，便于在测试中注入内存实现。
type SecretStore interface {
	Get(key string) (string, error)
	Set(key, value string) error
	Delete(key string) error
}

// mygoSecretStore 使用 MyGo 系统凭据服务保存密钥（绝不写入 config.json）。
type mygoSecretStore struct{}

func (mygoSecretStore) Get(key string) (string, error) {
	data, err := mygo.Secrets.Service(secretServiceName).Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func (mygoSecretStore) Set(key, value string) error {
	return mygo.Secrets.Service(secretServiceName).Set(key, []byte(value))
}

func (mygoSecretStore) Delete(key string) error {
	return mygo.Secrets.Service(secretServiceName).Delete(key)
}

// memorySecretStore 是测试与无系统凭据环境使用的内存密钥实现。
type memorySecretStore struct {
	mu   sync.Mutex
	data map[string]string
}

func newMemorySecretStore() *memorySecretStore {
	return &memorySecretStore{data: map[string]string{}}
}

func (m *memorySecretStore) Get(key string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.data[key], nil
}

func (m *memorySecretStore) Set(key, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.data == nil {
		m.data = map[string]string{}
	}
	m.data[key] = value
	return nil
}

func (m *memorySecretStore) Delete(key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.data, key)
	return nil
}

// AppConfig 是 Aporis 桌面端的持久化配置；不包含任何 API Key 字段。
type AppConfig struct {
	ReviewAfter         map[string]string `json:"review_after,omitempty"`
	CourseNames         map[string]string `json:"course_names,omitempty"`
	StudyPreferences    string            `json:"study_preferences,omitempty"`
	ProviderMode        string            `json:"provider_mode"`
	BaseURL             string            `json:"base_url"`
	Model               string            `json:"model"`
	SupportsVision      string            `json:"supports_vision"`
	NotesDir            string            `json:"notes_dir"`
	DBPath              string            `json:"db_path"`
	AgentSpecPath       string            `json:"agent_spec_path"`
	ActivePackID        string            `json:"active_pack_id"`
	CustomPacks         []plugin.RulePack `json:"custom_packs,omitempty"`
	EnableSemanticCheck bool              `json:"enable_semantic_check"`
	GuardPresetOverride string            `json:"guard_preset_override"`
	DarkMode            bool              `json:"dark_mode"`
	ShowDevDiagnostics  bool              `json:"show_dev_diagnostics,omitempty"`
	WebSearchEnabled    bool              `json:"web_search_enabled"`
	WebSearchProvider   string            `json:"web_search_provider"`
	TrustedPlugins      map[string]bool   `json:"trusted_plugins,omitempty"`
	EnabledPlugins      map[string]bool   `json:"enabled_plugins,omitempty"`
}

func defaultConfigDir() string {
	if dir, err := os.UserConfigDir(); err == nil && strings.TrimSpace(dir) != "" {
		return filepath.Join(dir, "Aporis")
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".config", "Aporis")
	}
	return "Aporis"
}

func resolveConfigDir(configDir string) string {
	if d := strings.TrimSpace(configDir); d != "" {
		return d
	}
	return defaultConfigDir()
}

func configFilePath(configDir string) string {
	return filepath.Join(resolveConfigDir(configDir), "config.json")
}

// DefaultAppConfig 返回给定配置目录下的默认配置。
func DefaultAppConfig(configDir string) AppConfig {
	dir := resolveConfigDir(configDir)
	return AppConfig{
		ProviderMode:        defaultProviderMode,
		BaseURL:             defaultOpenAIBaseURL,
		Model:               defaultModel,
		SupportsVision:      defaultVisionMode,
		NotesDir:            filepath.Join(dir, "notes"),
		DBPath:              filepath.Join(dir, "aporis.db"),
		AgentSpecPath:       engine.ResolveAgentSpecPath(""),
		ActivePackID:        defaultPackID,
		EnableSemanticCheck: false,
		GuardPresetOverride: "",
		DarkMode:            false,
		ShowDevDiagnostics:  false,
		WebSearchEnabled:    true,
		WebSearchProvider:   "auto",
	}
}

func validPresetOverride(preset string) bool {
	switch plugin.GuardPreset(preset) {
	case "", plugin.PresetStrict, plugin.PresetBalanced, plugin.PresetRelaxed:
		return true
	}
	return false
}

func normalizeAppConfig(cfg AppConfig, configDir string) AppConfig {
	dir := resolveConfigDir(configDir)
	if cfg.ProviderMode == "" {
		cfg.ProviderMode = defaultProviderMode
	}
	switch cfg.ProviderMode {
	case "mock", "openai", "ollama":
	default:
		cfg.ProviderMode = defaultProviderMode
	}
	if cfg.BaseURL == "" {
		if cfg.ProviderMode == "ollama" {
			cfg.BaseURL = defaultOllamaBaseURL
		} else {
			cfg.BaseURL = defaultOpenAIBaseURL
		}
	}
	if cfg.Model == "" {
		cfg.Model = defaultModel
	}
	switch cfg.SupportsVision {
	case "auto", "yes", "no":
	default:
		cfg.SupportsVision = defaultVisionMode
	}
	if cfg.NotesDir == "" {
		cfg.NotesDir = filepath.Join(dir, "notes")
	}
	if cfg.DBPath == "" {
		cfg.DBPath = filepath.Join(dir, "aporis.db")
	}
	if cfg.AgentSpecPath == "" {
		cfg.AgentSpecPath = engine.ResolveAgentSpecPath("")
	}
	if cfg.ActivePackID == "" {
		cfg.ActivePackID = defaultPackID
	}
	if !validPresetOverride(cfg.GuardPresetOverride) {
		cfg.GuardPresetOverride = ""
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.WebSearchProvider))
	switch provider {
	case "":
		// 旧版 config.json 不含联网搜索字段：默认开启 auto 联网查证。
		cfg.WebSearchProvider = "auto"
		cfg.WebSearchEnabled = true
	case "off":
		cfg.WebSearchProvider = "off"
		cfg.WebSearchEnabled = false
	case "auto", "wikipedia", "duckduckgo", "tavily", "bocha":
		cfg.WebSearchProvider = provider
	default:
		cfg.WebSearchProvider = "auto"
	}
	return cfg
}

// LoadAppConfig 读取 config.json；文件不存在时返回默认配置。
func LoadAppConfig(configDir string) (AppConfig, error) {
	dir := resolveConfigDir(configDir)
	path := configFilePath(dir)
	cfg := DefaultAppConfig(dir)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("读取配置文件 %q 失败: %w", path, err)
	}
	// Windows 编辑器可能在 UTF-8 文件头写入 BOM。只跳过开头的一个，保留字段内容。
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return cfg, fmt.Errorf("解析配置文件 %q 失败: %w", path, err)
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("解析配置文件 %q 失败: %w", path, err)
	}
	// 未显式写入 base_url 时按供应商模式选择默认地址。
	if _, ok := raw["base_url"]; !ok {
		if cfg.ProviderMode == "ollama" {
			cfg.BaseURL = defaultOllamaBaseURL
		} else {
			cfg.BaseURL = defaultOpenAIBaseURL
		}
	}
	return normalizeAppConfig(cfg, dir), nil
}

func writeConfigAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建配置目录 %q 失败: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时配置文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("写入临时配置文件失败: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("同步临时配置文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("关闭临时配置文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		if _, statErr := os.Stat(path); statErr == nil {
			if rmErr := os.Remove(path); rmErr == nil {
				if err = os.Rename(tmpPath, path); err == nil {
					return nil
				}
			}
		}
		cleanup()
		return fmt.Errorf("替换配置文件 %q 失败: %w", path, err)
	}
	return nil
}

// SaveAppConfig 规范化配置后原子写入 <configDir>/config.json。
func SaveAppConfig(configDir string, cfg AppConfig) error {
	dir := resolveConfigDir(configDir)
	cfg = normalizeAppConfig(cfg, dir)
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化配置失败: %w", err)
	}
	return writeConfigAtomic(configFilePath(dir), append(data, '\n'))
}
