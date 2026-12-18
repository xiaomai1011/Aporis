package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// 能力插件类型常量。外部可执行能力插件通过 plugin.yaml / plugin.json 声明自身类型，
// 由宿主按类型接入导入、检索、导出与记忆同步流程。
const (
	KindIngester   = "ingester"
	KindSearcher   = "searcher"
	KindExporter   = "exporter"
	KindMemorySync = "memory_sync"
)

// 能力插件超时边界（秒）。默认 10s，最小 1s，最大 30s。
const (
	DefaultPluginTimeoutSeconds = 10
	MinPluginTimeoutSeconds     = 1
	MaxPluginTimeoutSeconds     = 30
)

// CapabilityManifest 描述一个外部可执行能力插件的清单。
// 安全约定：清单本身不授予信任；外部插件默认 Trusted=false、Enabled=false。
type CapabilityManifest struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Version        string   `json:"version"`
	Description    string   `json:"description"`
	Author         string   `json:"author"`
	Kind           string   `json:"kind"`        // ingester | searcher | exporter | memory_sync
	Command        []string `json:"command"`     // 如 ["go", "run", "."] 或 ["./plugin.exe"]
	Permissions    []string `json:"permissions"` // 如 ["read_files", "network", "local_http", "write_notes"]
	TimeoutSeconds int      `json:"timeout_seconds"`
	Homepage       string   `json:"homepage,omitempty"`
	Dir            string   `json:"-"` // 所在本地目录（加载时回填）
	Builtin        bool     `json:"builtin,omitempty"`
}

// NormalizeTimeoutSeconds 将超时归一化到 [1, 30] 秒；非正数回落到默认 10 秒。
func NormalizeTimeoutSeconds(t int) int {
	if t <= 0 {
		return DefaultPluginTimeoutSeconds
	}
	if t > MaxPluginTimeoutSeconds {
		return MaxPluginTimeoutSeconds
	}
	return t
}

// NormalizeCapabilityManifest 清理清单中的元数据空白并归一化超时。
func NormalizeCapabilityManifest(m CapabilityManifest) CapabilityManifest {
	m.ID = strings.TrimSpace(m.ID)
	m.Name = strings.TrimSpace(m.Name)
	m.Version = strings.TrimSpace(m.Version)
	m.Description = strings.TrimSpace(m.Description)
	m.Author = strings.TrimSpace(m.Author)
	m.Kind = strings.TrimSpace(m.Kind)
	m.Homepage = strings.TrimSpace(m.Homepage)
	m.TimeoutSeconds = NormalizeTimeoutSeconds(m.TimeoutSeconds)
	if len(m.Permissions) > 0 {
		perms := make([]string, 0, len(m.Permissions))
		for _, p := range m.Permissions {
			p = strings.TrimSpace(p)
			if p != "" {
				perms = append(perms, p)
			}
		}
		m.Permissions = perms
	}
	return m
}

// ValidatePluginID 校验插件 ID 仅包含字母、数字、- 与 _，杜绝路径穿越字符。
func ValidatePluginID(id string) error {
	if id == "" {
		return errors.New("插件 ID 不能为空")
	}
	if len(id) > 128 {
		return fmt.Errorf("插件 ID 过长（最多 128 字符）: %q", id)
	}
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return fmt.Errorf("插件 ID 含非法字符 %q（仅允许字母、数字、- 与 _）: %q", r, id)
	}
	return nil
}

// ValidCapabilityKind 判断插件类型是否受支持。
func ValidCapabilityKind(kind string) bool {
	switch kind {
	case KindIngester, KindSearcher, KindExporter, KindMemorySync:
		return true
	}
	return false
}

// hasParentDirSegment 判断参数中是否出现 ".." 路径段（同时识别 / 与 \ 分隔符）。
func hasParentDirSegment(s string) bool {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' })
	for _, p := range parts {
		if p == ".." {
			return true
		}
	}
	return false
}

// validateCommandArgs 校验命令非空且不存在路径穿越段。
func validateCommandArgs(command []string) error {
	if len(command) == 0 || strings.TrimSpace(command[0]) == "" {
		return errors.New("插件清单缺少可执行命令 Command")
	}
	for _, arg := range command {
		if hasParentDirSegment(arg) {
			return fmt.Errorf("插件命令路径越界（禁止 .. 路径穿越）: %q", arg)
		}
	}
	return nil
}

// ValidateCapabilityManifest 严格校验能力插件清单的合法性。
func ValidateCapabilityManifest(m CapabilityManifest) error {
	if err := ValidatePluginID(strings.TrimSpace(m.ID)); err != nil {
		return err
	}
	if strings.TrimSpace(m.Name) == "" {
		return errors.New("插件清单缺少名称 Name")
	}
	if !ValidCapabilityKind(strings.TrimSpace(m.Kind)) {
		return fmt.Errorf("插件类型 Kind 非法: %q（仅支持 ingester / searcher / exporter / memory_sync）", m.Kind)
	}
	if err := validateCommandArgs(m.Command); err != nil {
		return err
	}
	return nil
}

// ParseCapabilityManifest 解析 JSON 或简洁 YAML 格式的插件清单，并完成严格校验与超时归一化。
func ParseCapabilityManifest(data []byte) (CapabilityManifest, error) {
	data = []byte(strings.TrimPrefix(string(data), "\ufeff"))
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return CapabilityManifest{}, errors.New("插件清单内容不能为空")
	}

	var m CapabilityManifest
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal([]byte(trimmed), &m); err != nil {
			return CapabilityManifest{}, fmt.Errorf("解析插件清单 JSON 失败: %w", err)
		}
	} else {
		parsed, err := parseCapabilityManifestYAML(trimmed)
		if err != nil {
			return CapabilityManifest{}, err
		}
		m = parsed
	}

	m = NormalizeCapabilityManifest(m)
	if err := ValidateCapabilityManifest(m); err != nil {
		return CapabilityManifest{}, err
	}
	return m, nil
}

// LoadCapabilityManifest 读取并解析指定路径的插件清单，同时回填插件所在目录 Dir。
func LoadCapabilityManifest(path string) (CapabilityManifest, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return CapabilityManifest{}, errors.New("插件清单路径不能为空")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return CapabilityManifest{}, fmt.Errorf("读取插件清单 %q 失败: %w", path, err)
	}
	m, err := ParseCapabilityManifest(data)
	if err != nil {
		return CapabilityManifest{}, fmt.Errorf("加载插件清单 %q 失败: %w", path, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return CapabilityManifest{}, fmt.Errorf("解析插件清单绝对路径 %q 失败: %w", path, err)
	}
	m.Dir = filepath.Dir(abs)
	return m, nil
}

func unquoteManifestValue(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 {
		if s[0] == '"' && s[len(s)-1] == '"' {
			if unq, err := strconv.Unquote(s); err == nil {
				return unq
			}
			return s[1 : len(s)-1]
		}
		if s[0] == '\'' && s[len(s)-1] == '\'' {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func parseInlineManifestList(val string) ([]string, error) {
	val = strings.TrimSpace(val)
	if !strings.HasPrefix(val, "[") || !strings.HasSuffix(val, "]") {
		return nil, errors.New("不是方括号数组")
	}
	var arr []string
	if err := json.Unmarshal([]byte(val), &arr); err == nil {
		return arr, nil
	}
	inner := strings.TrimSpace(val[1 : len(val)-1])
	if inner == "" {
		return []string{}, nil
	}
	parts := strings.Split(inner, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, unquoteManifestValue(p))
	}
	return out, nil
}

func assignManifestScalar(m *CapabilityManifest, key, val string) error {
	switch key {
	case "id":
		m.ID = val
	case "name":
		m.Name = val
	case "version":
		m.Version = val
	case "description":
		m.Description = val
	case "author":
		m.Author = val
	case "kind":
		m.Kind = val
	case "homepage":
		m.Homepage = val
	case "timeout_seconds":
		n, err := strconv.Atoi(strings.TrimSpace(val))
		if err != nil {
			return fmt.Errorf("插件清单 timeout_seconds 不是整数: %q", val)
		}
		m.TimeoutSeconds = n
	case "builtin":
		b, err := strconv.ParseBool(strings.TrimSpace(val))
		if err != nil {
			return fmt.Errorf("插件清单 builtin 不是布尔值: %q", val)
		}
		m.Builtin = b
	}
	return nil
}

// parseCapabilityManifestYAML 解析简洁 YAML：支持 key: value、行内数组与缩进列表。
func parseCapabilityManifestYAML(text string) (CapabilityManifest, error) {
	var m CapabilityManifest
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	lists := map[string][]string{}
	currentList := ""

	for i := 0; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if currentList != "" && (strings.HasPrefix(t, "- ") || t == "-") {
			item := ""
			if len(t) > 1 {
				item = strings.TrimSpace(t[1:])
			}
			lists[currentList] = append(lists[currentList], unquoteManifestValue(item))
			continue
		}

		idx := strings.Index(t, ":")
		if idx <= 0 {
			return CapabilityManifest{}, fmt.Errorf("插件清单第 %d 行缺少冒号: %q", i+1, t)
		}
		key := strings.TrimSpace(t[:idx])
		val := strings.TrimSpace(t[idx+1:])
		currentList = ""

		switch {
		case val == "":
			lists[key] = []string{}
			currentList = key
		case val == "|" || val == "|-" || val == ">" || val == ">-":
			var block []string
			for i+1 < len(lines) {
				next := lines[i+1]
				if strings.TrimSpace(next) != "" && !strings.HasPrefix(next, " ") && !strings.HasPrefix(next, "\t") {
					break
				}
				block = append(block, next)
				i++
			}
			indent := -1
			for _, bl := range block {
				if strings.TrimSpace(bl) == "" {
					continue
				}
				n := len(bl) - len(strings.TrimLeft(bl, " \t"))
				if indent < 0 || n < indent {
					indent = n
				}
			}
			if indent < 0 {
				indent = 0
			}
			for j, bl := range block {
				if len(bl) >= indent {
					block[j] = bl[indent:]
				}
			}
			if err := assignManifestScalar(&m, key, strings.TrimRight(strings.Join(block, "\n"), "\n")); err != nil {
				return CapabilityManifest{}, err
			}
		case strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]"):
			items, err := parseInlineManifestList(val)
			if err != nil {
				return CapabilityManifest{}, fmt.Errorf("插件清单第 %d 行 %s 列表格式错误: %w", i+1, key, err)
			}
			lists[key] = items
		case key == "command" || key == "permissions":
			lists[key] = []string{unquoteManifestValue(val)}
		default:
			if err := assignManifestScalar(&m, key, unquoteManifestValue(val)); err != nil {
				return CapabilityManifest{}, err
			}
		}
	}

	if items, ok := lists["command"]; ok {
		m.Command = append([]string(nil), items...)
	}
	if items, ok := lists["permissions"]; ok {
		m.Permissions = append([]string(nil), items...)
	}
	return m, nil
}
