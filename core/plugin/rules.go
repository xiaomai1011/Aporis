package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/xiaomai1011/pedagogy-harness/core/guardrail"
)

// GuardPreset 是防泄题护栏的松紧档位。
type GuardPreset string

const (
	PresetStrict   GuardPreset = "strict"
	PresetBalanced GuardPreset = "balanced"
	PresetRelaxed  GuardPreset = "relaxed"
)

// RulePack 描述一套可导入导出的教学风格与护栏规则包。
type RulePack struct {
	ID                   string      `json:"id"`
	Name                 string      `json:"name"`
	Description          string      `json:"description"`
	Author               string      `json:"author"`
	Builtin              bool        `json:"builtin"`
	StyleDirectives      string      `json:"style_directives"`
	GuardPreset          GuardPreset `json:"guard_preset"`
	PassThreshold        float64     `json:"pass_threshold"`
	EnableSemanticCheck  bool        `json:"enable_semantic_check"`
	WeaknessNoteTemplate string      `json:"weakness_note_template,omitempty"`
}

// BuiltinRulePacks 返回内置官方教学风格规则包的副本。
func BuiltinRulePacks() []RulePack {
	return []RulePack{
		{
			ID:          "ladder",
			Name:        "阶梯提示",
			Description: "严谨的 L1 定位 → L2 思路 → L3 关键步引导，默认教学风格。",
			Author:      "Aporis",
			Builtin:     true,
			StyleDirectives: "采用阶梯式提示：L1 只给关键词与原文定位线索；L2 拆解思路与步骤框架；" +
				"L3 只点出最关键的一步或必要检查点。严禁跳级直接给出答案或完整推导。",
			GuardPreset:         PresetBalanced,
			EnableSemanticCheck: false,
		},
		{
			ID:          "feynman",
			Name:        "费曼反问",
			Description: "要求学习者用大白话讲透概念，针对模糊或跳步处连续追问。",
			Author:      "Aporis",
			Builtin:     true,
			StyleDirectives: "采用费曼学习法：始终要求学习者用自己的大白话把概念讲清楚；" +
				"发现表述含糊、照搬术语或逻辑跳步时，只针对该处连续反问，直到学习者能独立讲透。",
			GuardPreset:         PresetStrict,
			EnableSemanticCheck: true,
		},
		{
			ID:          "code-boundary",
			Name:        "源码边界拷问",
			Description: "围绕源码实现、边界输入、空值、并发与异常回退路径深度拷问。",
			Author:      "Aporis",
			Builtin:     true,
			StyleDirectives: "采用源码边界拷问风格：围绕源码实现细节追问边界输入、空值、并发竞争、异常与回退路径；" +
				"每次只抛出一个具体的边界场景问题，要求学习者先定位源码依据再作答。",
			GuardPreset:         PresetStrict,
			EnableSemanticCheck: true,
		},
	}
}

// FindBuiltinPack 按 ID 查找内置规则包。
func FindBuiltinPack(id string) (RulePack, bool) {
	for _, p := range BuiltinRulePacks() {
		if p.ID == id {
			return p, true
		}
	}
	return RulePack{}, false
}

func presetThreshold(preset GuardPreset) float64 {
	switch preset {
	case PresetStrict:
		return 0.85
	case PresetRelaxed:
		return 0.70
	default:
		return 0.80
	}
}

// ToGuardConfig 将规则包转换为护栏配置；enableSemanticOverride 非 nil 时优先覆盖语义复查开关。
func (p RulePack) ToGuardConfig(enableSemanticOverride *bool) guardrail.Config {
	cfg := guardrail.DefaultConfig()
	if p.PassThreshold > 0 {
		cfg.PassThreshold = p.PassThreshold
	} else {
		cfg.PassThreshold = presetThreshold(p.GuardPreset)
	}
	switch p.GuardPreset {
	case PresetStrict:
		cfg.OverlapLimits[1], cfg.OverlapLimits[2], cfg.OverlapLimits[3] = 0.25, 0.40, 0.55
	case PresetRelaxed:
		cfg.OverlapLimits[1], cfg.OverlapLimits[2], cfg.OverlapLimits[3] = 0.45, 0.60, 0.75
	}
	if enableSemanticOverride != nil {
		cfg.EnableSemanticCheck = *enableSemanticOverride
	} else {
		cfg.EnableSemanticCheck = p.EnableSemanticCheck
	}
	return cfg
}

// FormatRulePackYAML 将规则包序列化为简洁的 key: value YAML 文本。
func FormatRulePackYAML(p RulePack) string {
	var b strings.Builder
	writeKV := func(k, v string) { b.WriteString(k + ": " + v + "\n") }
	writeKV("id", p.ID)
	writeKV("name", p.Name)
	writeKV("description", p.Description)
	writeKV("author", p.Author)
	writeKV("builtin", strconv.FormatBool(p.Builtin))
	writeKV("guard_preset", string(p.GuardPreset))
	writeKV("pass_threshold", strconv.FormatFloat(p.PassThreshold, 'g', -1, 64))
	writeKV("enable_semantic_check", strconv.FormatBool(p.EnableSemanticCheck))
	writeBlock := func(key, value string) {
		value = strings.TrimRight(strings.ReplaceAll(value, "\r\n", "\n"), "\n")
		if value == "" {
			writeKV(key, "")
			return
		}
		b.WriteString(key + ": |\n")
		for _, line := range strings.Split(value, "\n") {
			b.WriteString("  " + line + "\n")
		}
	}
	writeBlock("style_directives", p.StyleDirectives)
	if strings.TrimSpace(p.WeaknessNoteTemplate) != "" {
		writeBlock("weakness_note_template", p.WeaknessNoteTemplate)
	}
	return b.String()
}

// parseRulePackBlockScalar 解析块标量值，返回内容与块结束后的行下标。
func parseRulePackBlockScalar(lines []string, startIdx int, val string) (string, int) {
	if val != "|" && val != "|-" && val != ">" && val != ">-" {
		return unquoteValue(val), startIdx
	}
	i := startIdx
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
	return strings.TrimRight(strings.Join(block, "\n"), "\n"), i
}

func unquoteValue(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// ParseRulePack 自动识别 JSON（以 { 开头）或简洁 YAML，并校验必要字段。
func ParseRulePack(data []byte) (RulePack, error) {
	data = []byte(strings.TrimPrefix(string(data), "\ufeff"))
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" {
		return RulePack{}, errors.New("规则包内容不能为空")
	}
	var p RulePack
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal([]byte(trimmed), &p); err != nil {
			return RulePack{}, fmt.Errorf("解析规则包 JSON 失败: %w", err)
		}
	} else {
		lines := strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n")
		for i := 0; i < len(lines); i++ {
			line := lines[i]
			t := strings.TrimSpace(line)
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			key, val, ok := strings.Cut(line, ":")
			if !ok {
				return RulePack{}, fmt.Errorf("规则包第 %d 行缺少冒号: %q", i+1, t)
			}
			key, val = strings.TrimSpace(key), strings.TrimSpace(val)
			switch key {
			case "style_directives":
				p.StyleDirectives, i = parseRulePackBlockScalar(lines, i, val)
			case "weakness_note_template":
				p.WeaknessNoteTemplate, i = parseRulePackBlockScalar(lines, i, val)
			case "id":
				p.ID = unquoteValue(val)
			case "name":
				p.Name = unquoteValue(val)
			case "description":
				p.Description = unquoteValue(val)
			case "author":
				p.Author = unquoteValue(val)
			case "guard_preset":
				p.GuardPreset = GuardPreset(unquoteValue(val))
			case "builtin":
				b, err := strconv.ParseBool(unquoteValue(val))
				if err != nil {
					return RulePack{}, fmt.Errorf("规则包 builtin 不是布尔值: %q", val)
				}
				p.Builtin = b
			case "pass_threshold":
				f, err := strconv.ParseFloat(unquoteValue(val), 64)
				if err != nil {
					return RulePack{}, fmt.Errorf("规则包 pass_threshold 不是数字: %q", val)
				}
				p.PassThreshold = f
			case "enable_semantic_check":
				b, err := strconv.ParseBool(unquoteValue(val))
				if err != nil {
					return RulePack{}, fmt.Errorf("规则包 enable_semantic_check 不是布尔值: %q", val)
				}
				p.EnableSemanticCheck = b
			}
		}
	}
	if strings.TrimSpace(p.Name) == "" {
		return RulePack{}, errors.New("规则包缺少名称 Name")
	}
	if strings.TrimSpace(p.StyleDirectives) == "" {
		return RulePack{}, errors.New("规则包缺少教学风格指令 StyleDirectives")
	}
	return p, nil
}

func writeFileAtomic(path string, data []byte) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("规则包文件路径不能为空")
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("创建规则包目录 %q 失败: %w", dir, err)
		}
	}
	tmp, err := os.CreateTemp(dir, ".rulepack-*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时规则包文件失败: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("写入临时规则包文件失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("关闭临时规则包文件失败: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("替换规则包文件 %q 失败: %w", path, err)
	}
	return nil
}

// SaveRulePackFile 按扩展名导出规则包：.json 输出缩进 JSON，其余输出简洁 YAML。
func SaveRulePackFile(path string, p RulePack) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return errors.New("规则包文件路径不能为空")
	}
	if strings.EqualFold(filepath.Ext(path), ".json") {
		data, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			return fmt.Errorf("序列化规则包 JSON 失败: %w", err)
		}
		return writeFileAtomic(path, append(data, '\n'))
	}
	return writeFileAtomic(path, []byte(FormatRulePackYAML(p)))
}

// LoadRulePackFile 读取并解析规则包文件（JSON 或简洁 YAML）。
func LoadRulePackFile(path string) (RulePack, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return RulePack{}, errors.New("规则包文件路径不能为空")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return RulePack{}, fmt.Errorf("读取规则包文件 %q 失败: %w", path, err)
	}
	return ParseRulePack(data)
}
