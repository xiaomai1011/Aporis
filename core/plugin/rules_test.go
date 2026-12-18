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
