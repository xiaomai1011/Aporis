package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuiltinRulePacks(t *testing.T) {
	packs := BuiltinRulePacks()
	if len(packs) != 3 {
		t.Fatalf("期望 3 个内置风格，实际 %d", len(packs))
	}
	wantIDs := map[string]GuardPreset{
		"ladder":        PresetBalanced,
		"feynman":       PresetStrict,
		"code-boundary": PresetStrict,
	}
	for _, p := range packs {
		if !p.Builtin || p.Name == "" || p.StyleDirectives == "" {
			t.Errorf("内置规则包字段不完整: %+v", p)
		}
		if want, ok := wantIDs[p.ID]; !ok || p.GuardPreset != want {
			t.Errorf("内置规则包 %q 档位不符: got %q", p.ID, p.GuardPreset)
		}
		if got, ok := FindBuiltinPack(p.ID); !ok || got.ID != p.ID {
			t.Errorf("FindBuiltinPack(%q) 未命中", p.ID)
		}
	}
	if _, ok := FindBuiltinPack("not-exist"); ok {
		t.Fatal("不存在的 ID 不应命中")
	}
	// 返回副本：修改不应污染后续调用。
	packs[0].Name = "被篡改"
	if again, _ := FindBuiltinPack("ladder"); again.Name == "被篡改" {
		t.Fatal("BuiltinRulePacks 应返回副本")
	}
}

func TestToGuardConfigPresets(t *testing.T) {
	strict, _ := FindBuiltinPack("feynman")
	cfg := strict.ToGuardConfig(nil)
	if cfg.PassThreshold != 0.85 {
		t.Fatalf("strict 阈值 = %v, want 0.85", cfg.PassThreshold)
	}
	if cfg.OverlapLimits[1] != 0.25 || cfg.OverlapLimits[2] != 0.40 || cfg.OverlapLimits[3] != 0.55 {
		t.Fatalf("strict 重合率上限不符: %+v", cfg.OverlapLimits)
	}
	if !cfg.EnableSemanticCheck {
		t.Fatal("feynman 默认应开启语义复查")
	}

	balanced, _ := FindBuiltinPack("ladder")
	cfg = balanced.ToGuardConfig(nil)
	if cfg.PassThreshold != 0.80 || cfg.OverlapLimits[1] != 0.35 || cfg.EnableSemanticCheck {
		t.Fatalf("balanced 配置不符: %+v", cfg)
	}

	relaxed := RulePack{GuardPreset: PresetRelaxed}
	cfg = relaxed.ToGuardConfig(nil)
	if cfg.PassThreshold != 0.70 {
		t.Fatalf("relaxed 阈值 = %v, want 0.70", cfg.PassThreshold)
	}
	if cfg.OverlapLimits[1] != 0.45 || cfg.OverlapLimits[2] != 0.60 || cfg.OverlapLimits[3] != 0.75 {
		t.Fatalf("relaxed 重合率上限不符: %+v", cfg.OverlapLimits)
	}

	custom := RulePack{GuardPreset: PresetStrict, PassThreshold: 0.91, EnableSemanticCheck: false}
	on := true
	if cfg := custom.ToGuardConfig(&on); cfg.PassThreshold != 0.91 || !cfg.EnableSemanticCheck {
		t.Fatalf("自定义阈值/覆盖开关未生效: %+v", cfg)
	}
	off := false
	if cfg := custom.ToGuardConfig(&off); cfg.EnableSemanticCheck {
		t.Fatal("override=false 应关闭语义复查")
	}
}

func TestParseRulePackYAMLAndJSONRoundTrip(t *testing.T) {
	orig := RulePack{
		ID: "custom-1", Name: "自定义风格", Description: "测试描述", Author: "tester", Builtin: false,
		StyleDirectives: "第一行指令\n第二行：含冒号与 # 号\n第三行",
		GuardPreset:     PresetStrict, PassThreshold: 0.88, EnableSemanticCheck: true,
	}
	text := FormatRulePackYAML(orig)
	if !strings.Contains(text, "style_directives: |") {
		t.Fatalf("YAML 未使用多行块: %s", text)
	}
	got, err := ParseRulePack([]byte(text))
	if err != nil {
		t.Fatalf("解析 YAML 失败: %v", err)
	}
	if got != orig {
		t.Fatalf("YAML 往返不一致:\n got=%+v\nwant=%+v", got, orig)
	}

	jsonData, _ := json.Marshal(orig)
	gotJSON, err := ParseRulePack(jsonData)
	if err != nil || gotJSON != orig {
		t.Fatalf("JSON 往返不一致: %+v err=%v", gotJSON, err)
	}
}

func TestRulePackWeaknessNoteTemplateRoundTrip(t *testing.T) {
	tmpl := "## {{.Title}}\n{{range .Items}}- {{.Title}}：{{.Reason}}\n{{end}}"
	orig := RulePack{
		ID: "custom-tpl", Name: "模板规则包", Description: "含盲区模板", Author: "tester",
		StyleDirectives:      "第一行指令\n第二行",
		GuardPreset:          PresetBalanced,
		PassThreshold:        0.82,
		EnableSemanticCheck:  true,
		WeaknessNoteTemplate: tmpl,
	}
	text := FormatRulePackYAML(orig)
	if !strings.Contains(text, "weakness_note_template: |\n") {
		t.Fatalf("YAML 未以块标量输出盲区模板:\n%s", text)
	}
	got, err := ParseRulePack([]byte(text))
	if err != nil {
		t.Fatalf("解析含模板 YAML 失败: %v", err)
	}
	if got != orig {
		t.Fatalf("YAML 往返不一致:\n got=%+v\nwant=%+v", got, orig)
	}

	jsonData, _ := json.Marshal(orig)
	gotJSON, err := ParseRulePack(jsonData)
	if err != nil || gotJSON != orig {
		t.Fatalf("JSON 往返不一致: %+v err=%v", gotJSON, err)
	}

	// 单行值与 |- / >- 块标量兼容
	inline := "name: 单行模板\nstyle_directives: 指令\nweakness_note_template: \"# {{.Title}}\"\n"
	if got, err := ParseRulePack([]byte(inline)); err != nil || got.WeaknessNoteTemplate != "# {{.Title}}" {
		t.Fatalf("单行模板解析失败: %+v err=%v", got, err)
	}
	for _, marker := range []string{"|-", ">", ">-"} {
		block := "name: 块模板\nstyle_directives: 指令\nweakness_note_template: " + marker + "\n  行一\n  行二\n"
		if got, err := ParseRulePack([]byte(block)); err != nil || got.WeaknessNoteTemplate != "行一\n行二" {
			t.Fatalf("%s 块模板解析失败: %+v err=%v", marker, got, err)
		}
	}

	// 旧版不含该字段的 YAML/JSON 规则包无损解析
	legacyYAML := "id: legacy\nname: 旧规则包\ndescription: 旧版\nstyle_directives: |\n  旧指令\nbuiltin: false\nguard_preset: balanced\npass_threshold: 0.8\nenable_semantic_check: false\n"
	gotLegacy, err := ParseRulePack([]byte(legacyYAML))
	if err != nil || gotLegacy.Name != "旧规则包" || gotLegacy.StyleDirectives != "旧指令" || gotLegacy.WeaknessNoteTemplate != "" {
		t.Fatalf("旧版 YAML 解析异常: %+v err=%v", gotLegacy, err)
	}
	legacyJSON := `{"id":"legacy","name":"旧规则包","style_directives":"旧指令","guard_preset":"balanced"}`
	gotLegacyJSON, err := ParseRulePack([]byte(legacyJSON))
	if err != nil || gotLegacyJSON.Name != "旧规则包" || gotLegacyJSON.WeaknessNoteTemplate != "" {
		t.Fatalf("旧版 JSON 解析异常: %+v err=%v", gotLegacyJSON, err)
	}

	// 空模板时 YAML 省略该字段
	noTmpl := FormatRulePackYAML(RulePack{ID: "x", Name: "无模板", StyleDirectives: "指令"})
	if strings.Contains(noTmpl, "weakness_note_template") {
		t.Fatalf("空模板不应输出该字段:\n%s", noTmpl)
	}
}

func TestParseRulePackRejectsInvalid(t *testing.T) {
	cases := []string{
		"",
		"   ",
		"{bad json",
		"name: 只有名字\nstyle_directives: \"\"\n",
		"style_directives: |\n  只有指令\n",
		"name: 无冒号测试",
		"name: x\nstyle_directives: y\npass_threshold: abc\n",
	}
	for _, c := range cases {
		if _, err := ParseRulePack([]byte(c)); err == nil {
			t.Errorf("非法输入应被拒绝: %q", c)
		}
	}
}

func TestRulePackFileImportExport(t *testing.T) {
	dir := t.TempDir()
	pack, _ := FindBuiltinPack("ladder")
	for _, name := range []string{"pack.json", "pack.yaml", "pack.yml"} {
		path := filepath.Join(dir, "nested", name)
		if err := SaveRulePackFile(path, pack); err != nil {
			t.Fatalf("SaveRulePackFile(%s): %v", name, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("读取导出文件失败: %v", err)
		}
		if strings.HasSuffix(name, ".json") && !strings.HasPrefix(strings.TrimSpace(string(data)), "{") {
			t.Fatalf(".json 应输出 JSON: %s", data)
		}
		if !strings.HasSuffix(name, ".json") && !strings.Contains(string(data), "style_directives: |") {
			t.Fatalf("%s 应输出简洁 YAML: %s", name, data)
		}
		got, err := LoadRulePackFile(path)
		if err != nil {
			t.Fatalf("LoadRulePackFile(%s): %v", name, err)
		}
		if got != pack {
			t.Fatalf("%s 导入导出不一致: got=%+v", name, got)
		}
	}
	if err := SaveRulePackFile("", pack); err == nil {
		t.Fatal("空路径应报错")
	}
	if _, err := LoadRulePackFile(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("缺失文件应报错")
	}
}
