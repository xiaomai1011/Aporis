package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/xiaomai1011/pedagogy-harness/core/grounding"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

// 外部能力插件子进程输出上限。
const (
	MaxPluginStdoutBytes int64 = 2 << 20 // 2MB
	MaxPluginStderrBytes int64 = 4 << 10 // 4KB
)

// RPCHost 是 stdio JSON-RPC 2.0 轻量宿主：每次调用拉起一个受控子进程，
// 写入单行 JSON-RPC 请求、读取单行响应，并强制应用超时与输出上限。
type RPCHost struct {
	// MaxStdoutBytes / MaxStderrBytes 可选覆盖默认输出上限（只能收紧，不能放大）。
	MaxStdoutBytes int64
	MaxStderrBytes int64
}

var defaultHost = &RPCHost{}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

// cappedBuffer 只保留前 limit 字节，但始终向写入方报告完整写入，避免子进程阻塞。
type cappedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int64
	total int64
}

func newCappedBuffer(limit int64) *cappedBuffer {
	return &cappedBuffer{limit: limit}
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.total += int64(len(p))
	if b.limit <= 0 {
		return len(p), nil
	}
	remaining := b.limit - int64(b.buf.Len())
	if remaining > 0 {
		if int64(len(p)) > remaining {
			_, _ = b.buf.Write(p[:remaining])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, b.buf.Len())
	copy(out, b.buf.Bytes())
	return out
}

func (b *cappedBuffer) String() string { return string(b.Bytes()) }

func (b *cappedBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.total > int64(b.buf.Len())
}

func isPathLikeCommand(s string) bool {
	if s == "" {
		return false
	}
	if filepath.IsAbs(s) {
		return true
	}
	if strings.ContainsAny(s, `/\`) {
		return true
	}
	if s == "." || s == ".." {
		return true
	}
	return strings.HasPrefix(s, "./") || strings.HasPrefix(s, ".\\")
}

// resolvePluginCommand 校验命令路径不越界并解析出实际可执行路径。
// 裸命令（如 go）走 PATH 查找；相对路径必须落在插件自身目录内；绝对路径须无 .. 穿越段。
func resolvePluginCommand(m CapabilityManifest) (string, error) {
	if err := validateCommandArgs(m.Command); err != nil {
		return "", err
	}
	cmd0 := m.Command[0]
	if !isPathLikeCommand(cmd0) {
		return cmd0, nil
	}
	if filepath.IsAbs(cmd0) {
		return filepath.Clean(cmd0), nil
	}
	base := strings.TrimSpace(m.Dir)
	if base == "" {
		base = "."
	}
	absBase, err := filepath.Abs(base)
	if err != nil {
		return "", fmt.Errorf("解析插件目录失败: %w", err)
	}
	target := filepath.Clean(filepath.Join(absBase, cmd0))
	rel, err := filepath.Rel(absBase, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("插件命令路径越界（不得超出插件目录）: %q", cmd0)
	}
	return target, nil
}

// Call 向插件发送一次 JSON-RPC 2.0 调用并解析首个响应行。
// 超时上限由 manifest.TimeoutSeconds 归一化到 [1, 30] 秒（默认 10 秒）。
func (h *RPCHost) Call(ctx context.Context, manifest CapabilityManifest, method string, params, resultOut any) error {
	if h == nil {
		h = defaultHost
	}
	manifest = NormalizeCapabilityManifest(manifest)
	if err := ValidateCapabilityManifest(manifest); err != nil {
		return fmt.Errorf("插件清单无效: %w", err)
	}
	method = strings.TrimSpace(method)
	if method == "" {
		return errors.New("JSON-RPC 方法名不能为空")
	}
	if ctx == nil {
		ctx = context.Background()
	}

	timeout := time.Duration(NormalizeTimeoutSeconds(manifest.TimeoutSeconds)) * time.Second
	cmdPath, err := resolvePluginCommand(manifest)
	if err != nil {
		return fmt.Errorf("插件 %s 命令无效: %w", manifest.ID, err)
	}
	if strings.TrimSpace(manifest.Dir) != "" {
		info, statErr := os.Stat(manifest.Dir)
		if statErr != nil {
			return fmt.Errorf("插件 %s 工作目录不可用: %w", manifest.ID, statErr)
		}
		if !info.IsDir() {
			return fmt.Errorf("插件 %s 工作目录不是目录: %q", manifest.ID, manifest.Dir)
		}
	}

	payload, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      1,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return fmt.Errorf("序列化 JSON-RPC 请求失败: %w", err)
	}
	payload = append(payload, '\n')

	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stdoutLimit := MaxPluginStdoutBytes
	if h.MaxStdoutBytes > 0 && h.MaxStdoutBytes < stdoutLimit {
		stdoutLimit = h.MaxStdoutBytes
	}
	stderrLimit := MaxPluginStderrBytes
	if h.MaxStderrBytes > 0 && h.MaxStderrBytes < stderrLimit {
		stderrLimit = h.MaxStderrBytes
	}

	stdout := newCappedBuffer(stdoutLimit)
	stderr := newCappedBuffer(stderrLimit)

	cmd := exec.CommandContext(callCtx, cmdPath, manifest.Command[1:]...)
	hideSubprocessWindow(cmd)
	cmd.Dir = manifest.Dir
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.WaitDelay = 500 * time.Millisecond

	runErr := cmd.Run()
	if runErr != nil {
		if callCtx.Err() != nil {
			if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
				return fmt.Errorf("插件 %s 调用 %s 超时(%s): %w", manifest.ID, method, timeout, context.DeadlineExceeded)
			}
			return fmt.Errorf("插件 %s 调用 %s 已取消: %w", manifest.ID, method, callCtx.Err())
		}
		stderrText := strings.TrimSpace(stderr.String())
		if stderrText != "" {
			return fmt.Errorf("插件 %s 执行 %s 失败: %v; stderr: %s", manifest.ID, method, runErr, stderrText)
		}
		return fmt.Errorf("插件 %s 执行 %s 失败: %w", manifest.ID, method, runErr)
	}

	rawOut := stdout.Bytes()
	if idx := bytes.IndexByte(rawOut, '\n'); idx >= 0 {
		rawOut = rawOut[:idx]
	}
	line := bytes.TrimSpace(rawOut)
	if len(line) == 0 {
		if stdout.Truncated() {
			return fmt.Errorf("插件 %s 输出超过上限 %d 字节且未返回有效 JSON-RPC 响应", manifest.ID, stdoutLimit)
		}
		stderrText := strings.TrimSpace(stderr.String())
		if stderrText != "" {
			return fmt.Errorf("插件 %s 未返回 JSON-RPC 响应; stderr: %s", manifest.ID, stderrText)
		}
		return fmt.Errorf("插件 %s 未返回任何 JSON-RPC 响应", manifest.ID)
	}

	var resp rpcResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("解析插件 %s 的 JSON-RPC 响应失败: %w; 输出: %s", manifest.ID, err, truncateForError(string(line), 300))
	}
	if resp.JSONRPC != "" && resp.JSONRPC != "2.0" {
		return fmt.Errorf("插件 %s 返回了不支持的 JSON-RPC 版本: %q", manifest.ID, resp.JSONRPC)
	}
	if resp.Error != nil {
		return fmt.Errorf("插件 %s 返回错误 [%d]: %s", manifest.ID, resp.Error.Code, resp.Error.Message)
	}
	if resultOut != nil && len(resp.Result) > 0 && !bytes.Equal(bytes.TrimSpace(resp.Result), []byte("null")) {
		if err := json.Unmarshal(resp.Result, resultOut); err != nil {
			return fmt.Errorf("解析插件 %s 返回结果失败: %w", manifest.ID, err)
		}
	}
	return nil
}

func truncateForError(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "..."
}

// Call 使用默认宿主发起一次 JSON-RPC 调用。
func Call(ctx context.Context, manifest CapabilityManifest, method string, params, resultOut any) error {
	return defaultHost.Call(ctx, manifest, method, params, resultOut)
}

// PingResult 是 aporis.ping 的响应结构。
type PingResult struct {
	Name      string   `json:"name"`
	Version   string   `json:"version"`
	Methods   []string `json:"methods"`
	LatencyMs int64    `json:"latency_ms"`
}

// Ping 调用插件的 aporis.ping 能力探测方法。
func (h *RPCHost) Ping(ctx context.Context, manifest CapabilityManifest) (PingResult, error) {
	if h == nil {
		h = defaultHost
	}
	start := time.Now()
	var res PingResult
	if err := h.Call(ctx, manifest, "aporis.ping", nil, &res); err != nil {
		return PingResult{}, err
	}
	res.LatencyMs = time.Since(start).Milliseconds()
	if strings.TrimSpace(res.Name) == "" {
		res.Name = manifest.Name
	}
	if strings.TrimSpace(res.Version) == "" {
		res.Version = manifest.Version
	}
	return res, nil
}

// Ping 使用默认宿主调用 aporis.ping。
func Ping(ctx context.Context, manifest CapabilityManifest) (PingResult, error) {
	return defaultHost.Ping(ctx, manifest)
}

// SyncMemoryRequest 是 aporis.sync_memory 的请求参数。
type SyncMemoryRequest struct {
	Weaknesses    []memory.Weakness    `json:"weaknesses"`
	QuickRefCards []memory.QuickRefCard `json:"quick_ref_cards"`
	TargetDir     string               `json:"target_dir"`
	DryRun        bool                 `json:"dry_run,omitempty"`
}

// SyncMemoryResult 是 aporis.sync_memory 的响应结构。
type SyncMemoryResult struct {
	Synced        bool   `json:"synced"`
	Skipped       bool   `json:"skipped"`
	Message       string `json:"message"`
	SnapshotPath  string `json:"snapshot_path,omitempty"`
	Endpoint      string `json:"endpoint,omitempty"`
	WeaknessCount int    `json:"weakness_count,omitempty"`
	CardCount     int    `json:"card_count,omitempty"`
}

// SyncMemory 调用 aporis.sync_memory，将盲区与速查卡同步到外部记忆服务。
func (h *RPCHost) SyncMemory(ctx context.Context, manifest CapabilityManifest, req SyncMemoryRequest) (SyncMemoryResult, error) {
	if h == nil {
		h = defaultHost
	}
	if req.Weaknesses == nil {
		req.Weaknesses = []memory.Weakness{}
	}
	if req.QuickRefCards == nil {
		req.QuickRefCards = []memory.QuickRefCard{}
	}
	var res SyncMemoryResult
	if err := h.Call(ctx, manifest, "aporis.sync_memory", req, &res); err != nil {
		return SyncMemoryResult{}, err
	}
	return res, nil
}

// SyncMemory 使用默认宿主调用 aporis.sync_memory。
func SyncMemory(ctx context.Context, manifest CapabilityManifest, req SyncMemoryRequest) (SyncMemoryResult, error) {
	return defaultHost.SyncMemory(ctx, manifest, req)
}

// ExportRequest 是 aporis.export 的请求参数。
type ExportRequest struct {
	OutputPath    string                `json:"output_path"`
	QuickRefCards []memory.QuickRefCard `json:"quick_ref_cards"`
	Weaknesses    []memory.Weakness     `json:"weaknesses"`
}

// ExportResult 是 aporis.export 的响应结构。
type ExportResult struct {
	OutputPath    string `json:"output_path"`
	CardCount     int    `json:"card_count"`
	QuickRefCount int    `json:"quick_ref_count,omitempty"`
	WeaknessCount int    `json:"weakness_count,omitempty"`
	Bytes         int    `json:"bytes,omitempty"`
	Message       string `json:"message,omitempty"`
}

// ExportCards 调用 aporis.export，将速查卡与盲区导出到指定路径。
func (h *RPCHost) ExportCards(ctx context.Context, manifest CapabilityManifest, req ExportRequest) (ExportResult, error) {
	if h == nil {
		h = defaultHost
	}
	if req.QuickRefCards == nil {
		req.QuickRefCards = []memory.QuickRefCard{}
	}
	if req.Weaknesses == nil {
		req.Weaknesses = []memory.Weakness{}
	}
	var res ExportResult
	if err := h.Call(ctx, manifest, "aporis.export", req, &res); err != nil {
		return ExportResult{}, err
	}
	return res, nil
}

// ExportCards 使用默认宿主调用 aporis.export。
func ExportCards(ctx context.Context, manifest CapabilityManifest, req ExportRequest) (ExportResult, error) {
	return defaultHost.ExportCards(ctx, manifest, req)
}

// RPCPluginSearcher 将外部搜索插件（aporis.search）适配为 grounding.Searcher。
type RPCPluginSearcher struct {
	Manifest CapabilityManifest
	Host     *RPCHost
}

// NewRPCPluginSearcher 基于外部搜索插件清单构造检索适配器。
func NewRPCPluginSearcher(manifest CapabilityManifest) *RPCPluginSearcher {
	return &RPCPluginSearcher{Manifest: manifest}
}

// Name 返回检索器名称（优先使用插件 ID）。
func (s *RPCPluginSearcher) Name() string {
	if s == nil {
		return "rpc-plugin"
	}
	if id := strings.TrimSpace(s.Manifest.ID); id != "" {
		return id
	}
	if name := strings.TrimSpace(s.Manifest.Name); name != "" {
		return name
	}
	return "rpc-plugin"
}

type searchParams struct {
	Query      string `json:"query"`
	MaxResults int    `json:"max_results"`
}

type searchResultEnvelope struct {
	Results []grounding.SearchResult `json:"results"`
}

// Search 调用外部搜索插件的 aporis.search 方法。
func (s *RPCPluginSearcher) Search(ctx context.Context, query string, maxResults int) ([]grounding.SearchResult, error) {
	if s == nil {
		return nil, errors.New("外部搜索插件未初始化")
	}
	if maxResults <= 0 {
		maxResults = 3
	}
	host := s.Host
	if host == nil {
		host = defaultHost
	}
	var raw json.RawMessage
	if err := host.Call(ctx, s.Manifest, "aporis.search", searchParams{
		Query:      query,
		MaxResults: maxResults,
	}, &raw); err != nil {
		return nil, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var results []grounding.SearchResult
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &results); err != nil {
			return nil, fmt.Errorf("解析搜索插件结果数组失败: %w", err)
		}
	} else {
		var env searchResultEnvelope
		if err := json.Unmarshal(trimmed, &env); err != nil {
			return nil, fmt.Errorf("解析搜索插件结果失败: %w", err)
		}
		results = env.Results
	}
	name := s.Name()
	for i := range results {
		if strings.TrimSpace(results[i].Source) == "" {
			results[i].Source = name
		}
	}
	if len(results) > maxResults {
		results = results[:maxResults]
	}
	return results, nil
}
