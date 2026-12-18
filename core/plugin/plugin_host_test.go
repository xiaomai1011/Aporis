package plugin

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xiaomai1011/pedagogy-harness/core/grounding"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

func TestParseCapabilityManifestJSONAndNormalize(t *testing.T) {
	raw := `{
	  "id": "demo-plugin_1",
	  "name": "Demo Plugin",
	  "version": "1.2.3",
	  "description": "demo capability plugin",
	  "author": "Aporis",
	  "kind": "searcher",
	  "command": ["go", "run", "."],
	  "permissions": ["network", "local_http"],
	  "timeout_seconds": 0,
	  "homepage": "https://example.com/demo",
	  "builtin": true
	}`
	m, err := ParseCapabilityManifest([]byte(raw))
	if err != nil {
		t.Fatalf("ParseCapabilityManifest(JSON) failed: %v", err)
	}
	if m.ID != "demo-plugin_1" || m.Name != "Demo Plugin" || m.Kind != KindSearcher {
		t.Fatalf("unexpected manifest fields: %+v", m)
	}
	if m.TimeoutSeconds != 10 {
		t.Fatalf("timeout_seconds=0 should normalize to 10, got %d", m.TimeoutSeconds)
	}
	if len(m.Command) != 3 || m.Command[0] != "go" || m.Command[2] != "." {
		t.Fatalf("unexpected command: %#v", m.Command)
	}
	if len(m.Permissions) != 2 || m.Permissions[1] != "local_http" {
		t.Fatalf("unexpected permissions: %#v", m.Permissions)
	}
	if !m.Builtin || m.Homepage != "https://example.com/demo" {
		t.Fatalf("unexpected metadata: %+v", m)
	}

	timeoutCases := []struct {
		in   int
		want int
	}{
		{-5, 10},
		{0, 10},
		{1, 1},
		{5, 5},
		{30, 30},
		{31, 30},
		{999, 30},
	}
	for _, tc := range timeoutCases {
		data := `{"id":"t","name":"T","kind":"ingester","command":["go"],"timeout_seconds":` + itoa(tc.in) + `}`
		got, err := ParseCapabilityManifest([]byte(data))
		if err != nil {
			t.Fatalf("timeout case %d failed: %v", tc.in, err)
		}
		if got.TimeoutSeconds != tc.want {
			t.Fatalf("timeout_seconds=%d normalized to %d, want %d", tc.in, got.TimeoutSeconds, tc.want)
		}
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	if neg {
		return "-" + string(digits)
	}
	return string(digits)
}

func TestParseCapabilityManifestYAML(t *testing.T) {
	yamlData := `
# Aporis capability plugin manifest
id: yaml-plugin
name: "YAML 插件"
version: 0.2.0
description: 简洁 YAML 清单示例
author: Aporis
kind: memory_sync
command:
  - go
  - run
  - "."
permissions:
  - local_http
  - network
timeout_seconds: 99
homepage: https://example.com/yaml
builtin: true
`
	m, err := ParseCapabilityManifest([]byte(yamlData))
	if err != nil {
		t.Fatalf("ParseCapabilityManifest(YAML) failed: %v", err)
	}
	if m.ID != "yaml-plugin" || m.Name != "YAML 插件" || m.Kind != KindMemorySync {
		t.Fatalf("unexpected YAML manifest: %+v", m)
	}
	if m.TimeoutSeconds != 30 {
		t.Fatalf("timeout_seconds=99 should clamp to 30, got %d", m.TimeoutSeconds)
	}
	if len(m.Command) != 3 || m.Command[0] != "go" || m.Command[1] != "run" || m.Command[2] != "." {
		t.Fatalf("unexpected YAML command: %#v", m.Command)
	}
	if len(m.Permissions) != 2 || m.Permissions[0] != "local_http" || m.Permissions[1] != "network" {
		t.Fatalf("unexpected YAML permissions: %#v", m.Permissions)
	}
	if !m.Builtin || m.Author != "Aporis" || m.Homepage != "https://example.com/yaml" {
		t.Fatalf("unexpected YAML metadata: %+v", m)
	}

	inline := `id: inline-plugin
name: Inline Plugin
kind: exporter
command: ["go", "run", "."]
permissions: ["write_notes"]
timeout_seconds: 7
`
	im, err := ParseCapabilityManifest([]byte(inline))
	if err != nil {
		t.Fatalf("ParseCapabilityManifest(inline YAML) failed: %v", err)
	}
	if im.ID != "inline-plugin" || im.Kind != KindExporter || im.TimeoutSeconds != 7 {
		t.Fatalf("unexpected inline manifest: %+v", im)
	}
	if len(im.Command) != 3 || len(im.Permissions) != 1 || im.Permissions[0] != "write_notes" {
		t.Fatalf("unexpected inline lists: command=%#v permissions=%#v", im.Command, im.Permissions)
	}
}

func TestParseCapabilityManifestRejectsInvalid(t *testing.T) {
	cases := []struct {
		name string
		data string
	}{
		{"path traversal id", `{"id":"../evil","name":"Evil","kind":"ingester","command":["go"]}`},
		{"slash id", `{"id":"foo/bar","name":"Bad","kind":"ingester","command":["go"]}`},
		{"backslash id", `{"id":"foo\\bar","name":"Bad","kind":"ingester","command":["go"]}`},
		{"space id", `{"id":"foo bar","name":"Bad","kind":"ingester","command":["go"]}`},
		{"empty id", `{"id":"","name":"Bad","kind":"ingester","command":["go"]}`},
		{"missing name", `{"id":"ok","name":"","kind":"ingester","command":["go"]}`},
		{"invalid kind", `{"id":"ok","name":"Bad","kind":"bogus","command":["go"]}`},
		{"empty command", `{"id":"ok","name":"Bad","kind":"ingester","command":[]}`},
		{"traversal command", `{"id":"ok","name":"Bad","kind":"ingester","command":["../evil.exe"]}`},
		{"traversal arg", `{"id":"ok","name":"Bad","kind":"ingester","command":["go","run","../../evil"]}`},
		{"malformed json", `{"id":"ok",`},
		{"malformed yaml", "id: broken\nthis line has no colon\n"},
		{"bad timeout yaml", "id: ok\nname: Bad\nkind: ingester\ncommand: [go]\ntimeout_seconds: abc\n"},
		{"empty content", "   \n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseCapabilityManifest([]byte(tc.data)); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestLoadCapabilityManifestSetsDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "plugin.yaml")
	content := "id: load-test\nname: Load Test\nkind: exporter\ncommand: [\"./plugin.exe\"]\ntimeout_seconds: 15\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	m, err := LoadCapabilityManifest(path)
	if err != nil {
		t.Fatalf("LoadCapabilityManifest failed: %v", err)
	}
	if filepath.Clean(m.Dir) != filepath.Clean(dir) {
		t.Fatalf("Dir=%q, want %q", m.Dir, dir)
	}
	if m.TimeoutSeconds != 15 || m.Kind != KindExporter {
		t.Fatalf("unexpected manifest: %+v", m)
	}
}

func TestDiscoverCapabilityPluginsRepo(t *testing.T) {
	root := filepath.Join("..", "..", "plugins")
	manifests, err := DiscoverCapabilityPlugins(root)
	if err != nil {
		t.Fatalf("DiscoverCapabilityPlugins(%q) failed: %v", root, err)
	}
	byID := make(map[string]CapabilityManifest, len(manifests))
	for _, m := range manifests {
		byID[m.ID] = m
	}

	pc, ok := byID["powercontext-bridge"]
	if !ok {
		t.Fatalf("powercontext-bridge not discovered; got %d manifests", len(manifests))
	}
	if pc.Kind != KindMemorySync {
		t.Fatalf("powercontext-bridge kind=%q, want %q", pc.Kind, KindMemorySync)
	}
	if len(pc.Permissions) == 0 || pc.Permissions[0] != "local_http" {
		t.Fatalf("powercontext-bridge permissions=%#v", pc.Permissions)
	}
	if pc.Dir == "" {
		t.Fatal("powercontext-bridge Dir should be populated")
	}

	anki, ok := byID["anki-tsv-exporter"]
	if !ok {
		t.Fatal("anki-tsv-exporter not discovered")
	}
	if anki.Kind != KindExporter {
		t.Fatalf("anki-tsv-exporter kind=%q, want %q", anki.Kind, KindExporter)
	}
	if len(anki.Permissions) == 0 || anki.Permissions[0] != "write_notes" {
		t.Fatalf("anki-tsv-exporter permissions=%#v", anki.Permissions)
	}

	for i := 1; i < len(manifests); i++ {
		if manifests[i-1].ID > manifests[i].ID {
			t.Fatalf("manifests not sorted by ID: %q > %q", manifests[i-1].ID, manifests[i].ID)
		}
	}
}

func TestDiscoverCapabilityPluginsSkipsBroken(t *testing.T) {
	root := t.TempDir()
	writePlugin := func(name, manifest string) {
		t.Helper()
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "plugin.yaml"), []byte(manifest), 0o644); err != nil {
			t.Fatalf("write manifest: %v", err)
		}
	}
	writePlugin("a-good", "id: good-a\nname: Good A\nkind: ingester\ncommand: [\"go\", \"run\", \".\"]\n")
	writePlugin("b-broken", "id: ../bad\nname: Broken\nkind: bogus\ncommand: []\n")
	writePlugin("c-good", "id: good-c\nname: Good C\nkind: exporter\ncommand: [\"./x\"]\n")
	writePlugin("d-dup", "id: good-a\nname: Duplicate A\nkind: searcher\ncommand: [\"./y\"]\n")

	manifests, err := DiscoverCapabilityPlugins(root)
	if err != nil {
		t.Fatalf("DiscoverCapabilityPlugins failed: %v", err)
	}
	if len(manifests) != 2 {
		t.Fatalf("got %d manifests, want 2: %#v", len(manifests), manifests)
	}
	if manifests[0].ID != "good-a" || manifests[1].ID != "good-c" {
		t.Fatalf("unexpected discovered IDs: %q, %q", manifests[0].ID, manifests[1].ID)
	}
}

func TestBuiltinCatalog(t *testing.T) {
	catalog := BuiltinCatalog()
	if len(catalog) < 3 {
		t.Fatalf("catalog has %d entries, want at least 3", len(catalog))
	}
	ids := map[string]CatalogEntry{}
	for _, entry := range catalog {
		ids[entry.ID] = entry
	}
	for _, want := range []string{"powercontext-bridge", "anki-tsv-exporter"} {
		entry, ok := ids[want]
		if !ok {
			t.Fatalf("catalog missing %s", want)
		}
		if !entry.Official || !entry.Builtin {
			t.Fatalf("catalog entry %s should be official/builtin: %+v", want, entry)
		}
	}
	foundRulePack := false
	for _, entry := range catalog {
		if entry.Kind == CatalogKindRulePack {
			foundRulePack = true
		}
	}
	if !foundRulePack {
		t.Fatal("catalog should include a rule pack example")
	}
}

// buildOfficialPlugin 将仓库中的官方参考插件编译到临时目录，避免测试期间使用较慢的 go run。
func buildOfficialPlugin(t *testing.T, id string) CapabilityManifest {
	t.Helper()
	pluginsRoot := filepath.Join("..", "..", "plugins")
	manifests, err := DiscoverCapabilityPlugins(pluginsRoot)
	if err != nil {
		t.Fatalf("discover plugins: %v", err)
	}
	var found CapabilityManifest
	ok := false
	for _, m := range manifests {
		if m.ID == id {
			found = m
			ok = true
			break
		}
	}
	if !ok {
		t.Fatalf("plugin %s not discovered under %s", id, pluginsRoot)
	}

	outDir := t.TempDir()
	binName := id
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	outPath := filepath.Join(outDir, binName)
	cmd := exec.Command("go", "build", "-o", outPath, ".")
	cmd.Dir = found.Dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s failed: %v\n%s", id, err, out)
	}

	found.Command = []string{outPath}
	found.Dir = outDir
	return found
}

func TestRPCHostPing(t *testing.T) {
	m := buildOfficialPlugin(t, "anki-tsv-exporter")
	res, err := Ping(context.Background(), m)
	if err != nil {
		t.Fatalf("Ping failed: %v", err)
	}
	if res.Name != "anki-tsv-exporter" {
		t.Fatalf("Ping name=%q, want anki-tsv-exporter", res.Name)
	}
	if res.Version == "" {
		t.Fatal("Ping version should not be empty")
	}
	if !containsString(res.Methods, "aporis.ping") || !containsString(res.Methods, "aporis.export") {
		t.Fatalf("Ping methods=%#v, want aporis.ping and aporis.export", res.Methods)
	}
	if res.LatencyMs < 0 {
		t.Fatalf("LatencyMs=%d, want >= 0", res.LatencyMs)
	}
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func TestRPCExportCardsAnkiTSV(t *testing.T) {
	m := buildOfficialPlugin(t, "anki-tsv-exporter")
	outPath := filepath.Join(t.TempDir(), "nested", "cards.tsv")

	req := ExportRequest{
		OutputPath: outPath,
		QuickRefCards: []memory.QuickRefCard{
			{
				ID:          "card-1",
				KPID:        "kp-1",
				Subject:     "算法",
				Title:       "快速排序",
				Summary:     "分区\t后递归\n平均 O(n log n)",
				Pitfalls:    "最坏\t情况 O(n^2)\n注意基准选择",
				Comparisons: "归并排序\n稳定",
				Citations: []memory.Citation{
					{Label: "算法导论", Locator: "p.1", URL: "https://example.com"},
				},
			},
			{
				ID:      "card-2",
				Title:   "第二张卡片",
				Summary: "简单摘要",
			},
		},
		Weaknesses: []memory.Weakness{
			{
				ID:      "w-1",
				KPID:    "kp-1",
				Subject: "算法",
				Title:   "递归边界",
				Reason:  "边界条件\t写错\n忘记空数组",
				Status:  memory.WeaknessActive,
			},
			{
				ID:     "w-2",
				Title:  "已解决盲区",
				Reason: "不应导出",
				Status: memory.WeaknessResolved,
			},
		},
	}

	res, err := ExportCards(context.Background(), m, req)
	if err != nil {
		t.Fatalf("ExportCards failed: %v", err)
	}
	if res.OutputPath != outPath {
		t.Fatalf("ExportResult.OutputPath=%q, want %q", res.OutputPath, outPath)
	}
	if res.CardCount != 3 {
		t.Fatalf("CardCount=%d, want 3 (2 cards + 1 active weakness)", res.CardCount)
	}
	if res.WeaknessCount != 1 {
		t.Fatalf("WeaknessCount=%d, want 1", res.WeaknessCount)
	}

	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read exported TSV: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "快速排序") || !strings.Contains(content, "递归边界") {
		t.Fatalf("exported TSV missing expected content:\n%s", content)
	}
	if strings.Contains(content, "不应导出") {
		t.Fatalf("resolved weakness should not be exported:\n%s", content)
	}
	if !strings.Contains(content, `\t`) || !strings.Contains(content, `\n`) {
		t.Fatalf("exported TSV should contain escaped \\t and \\n sequences:\n%s", content)
	}

	lines := strings.Split(strings.TrimRight(content, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("exported TSV has %d lines, want 3:\n%s", len(lines), content)
	}
	for i, line := range lines {
		if strings.Count(line, "\t") != 1 {
			t.Fatalf("line %d should contain exactly one tab separator, got %q", i, line)
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 2 || fields[0] == "" || fields[1] == "" {
			t.Fatalf("line %d has invalid TSV fields: %#v", i, fields)
		}
	}
}

func TestRPCSyncMemoryOfflineFallback(t *testing.T) {
	m := buildOfficialPlugin(t, "powercontext-bridge")
	t.Setenv("POWERCONTEXT_URL", "http://127.0.0.1:1")
	targetDir := t.TempDir()

	req := SyncMemoryRequest{
		TargetDir: targetDir,
		Weaknesses: []memory.Weakness{
			{ID: "w-1", Title: "递归边界", Reason: "边界漏判", Status: memory.WeaknessActive},
		},
		QuickRefCards: []memory.QuickRefCard{
			{ID: "c-1", Title: "快速排序", Summary: "分治"},
		},
	}
	res, err := SyncMemory(context.Background(), m, req)
	if err != nil {
		t.Fatalf("SyncMemory offline should degrade gracefully, got error: %v", err)
	}
	if res.Synced {
		t.Fatalf("Synced should be false when PowerContext is unreachable: %+v", res)
	}
	if !res.Skipped {
		t.Fatalf("Skipped should be true when degraded to snapshot: %+v", res)
	}
	if strings.TrimSpace(res.Message) == "" {
		t.Fatal("Message should describe the fallback")
	}
	if res.SnapshotPath == "" {
		t.Fatal("SnapshotPath should be set after fallback")
	}
	if filepath.Clean(filepath.Dir(res.SnapshotPath)) != filepath.Clean(targetDir) {
		t.Fatalf("snapshot dir=%q, want %q", filepath.Dir(res.SnapshotPath), targetDir)
	}
	data, err := os.ReadFile(res.SnapshotPath)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if !strings.Contains(string(data), "递归边界") || !strings.Contains(string(data), "快速排序") {
		t.Fatalf("snapshot missing data:\n%s", data)
	}
	var decoded struct {
		Weaknesses    []json.RawMessage `json:"weaknesses"`
		QuickRefCards []json.RawMessage `json:"quick_ref_cards"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("snapshot is not valid JSON: %v", err)
	}
	if len(decoded.Weaknesses) != 1 || len(decoded.QuickRefCards) != 1 {
		t.Fatalf("snapshot counts wrong: weaknesses=%d cards=%d", len(decoded.Weaknesses), len(decoded.QuickRefCards))
	}
}

func TestRPCSyncMemoryHTTPAndDryRun(t *testing.T) {
	m := buildOfficialPlugin(t, "powercontext-bridge")

	var mu sync.Mutex
	requests := 0
	var gotMethod string
	var gotBody struct {
		Weaknesses    []json.RawMessage `json:"weaknesses"`
		QuickRefCards []json.RawMessage `json:"quick_ref_cards"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requests++
		gotMethod = r.Method
		_ = json.Unmarshal(body, &gotBody)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	t.Setenv("POWERCONTEXT_URL", srv.URL)

	req := SyncMemoryRequest{
		TargetDir: t.TempDir(),
		Weaknesses: []memory.Weakness{
			{ID: "w-1", Title: "递归边界", Reason: "边界漏判", Status: memory.WeaknessActive},
		},
		QuickRefCards: []memory.QuickRefCard{
			{ID: "c-1", Title: "快速排序", Summary: "分治"},
		},
	}
	res, err := SyncMemory(context.Background(), m, req)
	if err != nil {
		t.Fatalf("SyncMemory online failed: %v", err)
	}
	if !res.Synced || res.Skipped {
		t.Fatalf("expected Synced=true Skipped=false, got %+v", res)
	}
	if strings.TrimSpace(res.Message) == "" {
		t.Fatal("Message should not be empty")
	}
	mu.Lock()
	if requests != 1 {
		t.Fatalf("requests=%d, want 1", requests)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("method=%q, want POST", gotMethod)
	}
	if len(gotBody.Weaknesses) != 1 || len(gotBody.QuickRefCards) != 1 {
		t.Fatalf("POST body counts wrong: weaknesses=%d cards=%d", len(gotBody.Weaknesses), len(gotBody.QuickRefCards))
	}
	mu.Unlock()

	dryReq := req
	dryReq.DryRun = true
	dryReq.TargetDir = t.TempDir()
	dryRes, err := SyncMemory(context.Background(), m, dryReq)
	if err != nil {
		t.Fatalf("SyncMemory dry_run failed: %v", err)
	}
	if dryRes.Synced || !dryRes.Skipped {
		t.Fatalf("dry_run should skip sync: %+v", dryRes)
	}
	if dryRes.SnapshotPath == "" {
		t.Fatal("dry_run should write a snapshot")
	}
	if _, err := os.Stat(dryRes.SnapshotPath); err != nil {
		t.Fatalf("dry_run snapshot missing: %v", err)
	}
	mu.Lock()
	if requests != 1 {
		t.Fatalf("dry_run should not call PowerContext; requests=%d", requests)
	}
	mu.Unlock()
}

func helperManifest(timeoutSeconds int) CapabilityManifest {
	return CapabilityManifest{
		ID:             "test-rpc-helper",
		Name:           "Test RPC Helper",
		Version:        "0.1.0",
		Kind:           KindSearcher,
		Command:        []string{os.Args[0], "-test.run=^TestHelperProcess$"},
		TimeoutSeconds: timeoutSeconds,
	}
}

func TestRPCPluginSearcherWithGrounder(t *testing.T) {
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	m := helperManifest(5)

	searcher := NewRPCPluginSearcher(m)
	if searcher.Name() != m.ID {
		t.Fatalf("Name()=%q, want %q", searcher.Name(), m.ID)
	}

	results, err := searcher.Search(context.Background(), "快速排序", 2)
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("got %d results, want 1", len(results))
	}
	if !strings.Contains(results[0].Title, "快速排序") {
		t.Fatalf("result title=%q should contain query", results[0].Title)
	}
	if results[0].Source != m.ID {
		t.Fatalf("result source=%q, want %q", results[0].Source, m.ID)
	}

	cfg := grounding.DefaultConfig()
	cfg.Timeout = 5 * time.Second
	cfg.MaxResults = 2
	grounder := grounding.NewGrounder(cfg, searcher)
	outcome := grounder.Ground(context.Background(), "请帮我解释一下快速排序")
	if len(outcome.Warnings) != 0 {
		t.Fatalf("unexpected grounding warnings: %#v", outcome.Warnings)
	}
	if len(outcome.Results) != 1 {
		t.Fatalf("grounding results=%d, want 1", len(outcome.Results))
	}
	if outcome.Provider != m.ID {
		t.Fatalf("grounding provider=%q, want %q", outcome.Provider, m.ID)
	}
	if len(outcome.Citations) != 1 || outcome.Citations[0].URL != "https://example.test/rpc" {
		t.Fatalf("unexpected citations: %#v", outcome.Citations)
	}
	if !strings.Contains(outcome.ContextText, "https://example.test/rpc") {
		t.Fatalf("context text missing URL:\n%s", outcome.ContextText)
	}
}

func TestRPCHostTimeoutKillsSubprocess(t *testing.T) {
	t.Setenv("GO_WANT_HELPER_PROCESS", "1")
	m := helperManifest(1)

	start := time.Now()
	err := Call(context.Background(), m, "aporis.slow", nil, nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded in error chain, got: %v", err)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
}

func TestInstalledPluginDefaultsUntrusted(t *testing.T) {
	m := CapabilityManifest{
		ID:      "external-demo",
		Name:    "External Demo",
		Kind:    KindExporter,
		Command: []string{"go"},
	}
	p := NewInstalledPlugin(m)
	if p.Enabled || p.Trusted || p.CanExecute() {
		t.Fatalf("new installed plugin must default to untrusted and disabled: %+v", p)
	}
	if err := p.Call(context.Background(), nil, "aporis.ping", nil, nil); err == nil {
		t.Fatal("untrusted plugin Call must be refused")
	}

	p.Enabled = true
	if p.CanExecute() {
		t.Fatal("enabled but untrusted plugin must not be executable")
	}
	if err := p.Call(context.Background(), nil, "aporis.ping", nil, nil); err == nil {
		t.Fatal("untrusted plugin Call must still be refused when enabled")
	}
}

func TestRPCHostRejectsInvalidManifestAndTraversal(t *testing.T) {
	cases := []CapabilityManifest{
		{ID: "../evil", Name: "Evil", Kind: KindExporter, Command: []string{"go"}},
		{ID: "evil", Name: "Evil", Kind: KindExporter, Command: []string{"../evil.exe"}},
		{ID: "evil", Name: "Evil", Kind: "unknown", Command: []string{"go"}},
		{ID: "evil", Name: "", Kind: KindExporter, Command: []string{"go"}},
		{ID: "evil", Name: "Evil", Kind: KindExporter, Command: nil},
	}
	for i, m := range cases {
		if err := Call(context.Background(), m, "aporis.ping", nil, nil); err == nil {
			t.Fatalf("case %d: expected validation error, got nil", i)
		}
	}
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	reader := bufio.NewReaderSize(os.Stdin, 1<<20)
	line, err := reader.ReadBytes('\n')
	if err != nil && err != io.EOF {
		os.Exit(1)
	}
	var req struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(line), &req); err != nil {
		os.Exit(1)
	}
	write := func(result any) {
		resp := map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  result,
		}
		data, err := json.Marshal(resp)
		if err != nil {
			os.Exit(1)
		}
		_, _ = os.Stdout.Write(append(data, '\n'))
		os.Exit(0)
	}
	switch req.Method {
	case "aporis.ping":
		write(map[string]any{
			"name":    "test-rpc-helper",
			"version": "0.1.0",
			"methods": []string{"aporis.search", "aporis.slow"},
		})
	case "aporis.search":
		var params struct {
			Query      string `json:"query"`
			MaxResults int    `json:"max_results"`
		}
		_ = json.Unmarshal(req.Params, &params)
		write(map[string]any{
			"results": []map[string]any{
				{
					"title":   "RPC 检索结果：" + params.Query,
					"url":     "https://example.test/rpc",
					"snippet": "来自外部搜索插件的参考摘要",
					"source":  "test-rpc-helper",
				},
			},
		})
	case "aporis.slow":
		time.Sleep(5 * time.Second)
		write(map[string]any{"ok": true})
	default:
		resp := map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"error": map[string]any{
				"code":    -32601,
				"message": "method not found",
			},
		}
		data, _ := json.Marshal(resp)
		_, _ = os.Stdout.Write(append(data, '\n'))
		os.Exit(0)
	}
}
