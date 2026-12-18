package plugin

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// InstalledPlugin 描述一个已安装的外部能力插件及其授权状态。
// 安全边界：任何外部可执行插件默认 Trusted=false、Enabled=false，
// 未经显式信任与启用，宿主绝不允许执行其子进程。
type InstalledPlugin struct {
	Manifest  CapabilityManifest `json:"manifest"`
	Enabled   bool               `json:"enabled"`
	Trusted   bool               `json:"trusted"`
	LastError string             `json:"last_error,omitempty"`
}

// NewInstalledPlugin 以默认关闭、未信任状态包装一个外部插件清单。
func NewInstalledPlugin(manifest CapabilityManifest) InstalledPlugin {
	return InstalledPlugin{
		Manifest: manifest,
		Enabled:  false,
		Trusted:  false,
	}
}

// CanExecute 仅当插件已被显式信任并启用时才返回 true。
func (p InstalledPlugin) CanExecute() bool {
	return p.Enabled && p.Trusted
}

// Call 在通过信任与启用门禁后，代理到 RPCHost 执行一次 JSON-RPC 调用。
func (p InstalledPlugin) Call(ctx context.Context, host *RPCHost, method string, params, resultOut any) error {
	if !p.CanExecute() {
		return fmt.Errorf("插件 %s 未经显式信任并启用，宿主拒绝执行", p.Manifest.ID)
	}
	if host == nil {
		host = defaultHost
	}
	return host.Call(ctx, p.Manifest, method, params, resultOut)
}

var manifestFileNames = []string{"plugin.yaml", "plugin.yml", "plugin.json"}

func findManifestFile(dir string) string {
	for _, name := range manifestFileNames {
		candidate := filepath.Join(dir, name)
		info, err := os.Stat(candidate)
		if err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

// DiscoverCapabilityPlugins 扫描传入目录的直接子目录中的 plugin.yaml / plugin.json。
// 单个损坏清单会被跳过，不会让一个坏插件瘫痪全局；结果按 ID 去重并排序。
func DiscoverCapabilityPlugins(dirs ...string) ([]CapabilityManifest, error) {
	var manifests []CapabilityManifest
	seen := make(map[string]struct{})
	var firstErr error
	readableDirs := 0

	for _, root := range dirs {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("读取插件目录 %q 失败: %w", root, err)
			}
			continue
		}
		readableDirs++
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			subDir := filepath.Join(root, entry.Name())
			manifestPath := findManifestFile(subDir)
			if manifestPath == "" {
				continue
			}
			m, err := LoadCapabilityManifest(manifestPath)
			if err != nil {
				// 损坏的单个清单跳过并继续。
				continue
			}
			if _, dup := seen[m.ID]; dup {
				continue
			}
			seen[m.ID] = struct{}{}
			manifests = append(manifests, m)
		}
	}

	sort.Slice(manifests, func(i, j int) bool { return manifests[i].ID < manifests[j].ID })
	if len(manifests) == 0 && readableDirs == 0 && firstErr != nil {
		return nil, firstErr
	}
	return manifests, nil
}

// CatalogKindRulePack 是插件目录中规则包示例的类型标识。
const CatalogKindRulePack = "rule_pack"

// CatalogEntry 描述插件市场 / 外部能力面板展示的官方目录元数据。
type CatalogEntry struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description"`
	Author      string   `json:"author"`
	Kind        string   `json:"kind"`
	Permissions []string `json:"permissions,omitempty"`
	Homepage    string   `json:"homepage,omitempty"`
	Directory   string   `json:"directory,omitempty"`
	Builtin     bool     `json:"builtin"`
	Official    bool     `json:"official"`
}

// BuiltinCatalog 返回 Aporis 官方能力插件与规则包示例目录。
func BuiltinCatalog() []CatalogEntry {
	return []CatalogEntry{
		{
			ID:          "powercontext-bridge",
			Name:        "PowerContext 记忆同步桥",
			Version:     "0.1.0",
			Description: "将 Aporis 的活跃盲区与速查卡同步到本机 PowerContext 服务，不可达时优雅降级为本地 JSON 快照。",
			Author:      "Aporis",
			Kind:        KindMemorySync,
			Permissions: []string{"local_http"},
			Homepage:    "https://github.com/xiaomai1011/pedagogy-harness",
			Directory:   "plugins/powercontext-bridge",
			Builtin:     true,
			Official:    true,
		},
		{
			ID:          "anki-tsv-exporter",
			Name:        "Anki TSV 导出器",
			Version:     "0.1.0",
			Description: "将知识点速查卡与活跃学习盲区导出为标准 Anki 制表符分隔 TSV 文件。",
			Author:      "Aporis",
			Kind:        KindExporter,
			Permissions: []string{"write_notes"},
			Homepage:    "https://github.com/xiaomai1011/pedagogy-harness",
			Directory:   "plugins/anki-tsv-exporter",
			Builtin:     true,
			Official:    true,
		},
		{
			ID:          "rulepack-starter",
			Name:        "自定义规则包示例",
			Version:     "0.1.0",
			Description: "通过 plugin.yaml 风格的简洁 YAML 规则包自定义教学风格、防泄题护栏档位与语义复查开关。",
			Author:      "Aporis",
			Kind:        CatalogKindRulePack,
			Homepage:    "https://github.com/xiaomai1011/pedagogy-harness",
			Builtin:     true,
			Official:    true,
		},
	}
}
