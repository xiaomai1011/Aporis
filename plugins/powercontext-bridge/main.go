package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	pluginName             = "powercontext-bridge"
	pluginVersion          = "0.1.0"
	defaultPowerContextURL = "http://127.0.0.1:8765"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type pingResult struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Methods []string `json:"methods"`
}

// 以下结构字段名与 core/memory 导出的 JSON 键保持一致。
type weakness struct {
	ID                string     `json:"ID"`
	KPID              string     `json:"KPID"`
	SessionID         string     `json:"SessionID"`
	SourceID          string     `json:"SourceID"`
	Subject           string     `json:"Subject"`
	Title             string     `json:"Title"`
	Reason            string     `json:"Reason"`
	ResolvedSessionID string     `json:"ResolvedSessionID"`
	Notes             string     `json:"Notes"`
	HintLevelUsed     int        `json:"HintLevelUsed"`
	GaveUp            bool       `json:"GaveUp"`
	Status            string     `json:"Status"`
	CreatedAt         time.Time  `json:"CreatedAt"`
	UpdatedAt         time.Time  `json:"UpdatedAt"`
	ResolvedAt        *time.Time `json:"ResolvedAt"`
}

type citation struct {
	SourceID string `json:"SourceID"`
	Label    string `json:"Label"`
	Locator  string `json:"Locator"`
	URL      string `json:"URL"`
}

type quickRefCard struct {
	ID          string     `json:"ID"`
	KPID        string     `json:"KPID"`
	SourceID    string     `json:"SourceID"`
	Subject     string     `json:"Subject"`
	Title       string     `json:"Title"`
	Summary     string     `json:"Summary"`
	Pitfalls    string     `json:"Pitfalls"`
	Comparisons string     `json:"Comparisons"`
	Citations   []citation `json:"Citations"`
	Revision    int        `json:"Revision"`
	CreatedAt   time.Time  `json:"CreatedAt"`
	UpdatedAt   time.Time  `json:"UpdatedAt"`
}

type syncParams struct {
	Weaknesses    []weakness     `json:"weaknesses"`
	QuickRefCards []quickRefCard `json:"quick_ref_cards"`
	TargetDir     string         `json:"target_dir"`
	DryRun        bool           `json:"dry_run"`
}

type syncPayload struct {
	Source        string         `json:"source"`
	ExportedAt    string         `json:"exported_at"`
	Endpoint      string         `json:"endpoint,omitempty"`
	Weaknesses    []weakness     `json:"weaknesses"`
	QuickRefCards []quickRefCard `json:"quick_ref_cards"`
}

type syncResult struct {
	Synced        bool   `json:"synced"`
	Skipped       bool   `json:"skipped"`
	Message       string `json:"message"`
	SnapshotPath  string `json:"snapshot_path,omitempty"`
	Endpoint      string `json:"endpoint,omitempty"`
	WeaknessCount int    `json:"weakness_count"`
	CardCount     int    `json:"card_count"`
}

func main() {
	reader := bufio.NewReaderSize(os.Stdin, 1<<20)
	line, err := reader.ReadBytes('\n')
	if err != nil && err != io.EOF {
		writeError(nil, -32700, "读取请求失败: "+err.Error())
		return
	}
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		writeError(nil, -32700, "JSON-RPC 请求为空")
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		writeError(nil, -32700, "解析 JSON-RPC 请求失败: "+err.Error())
		return
	}

	switch req.Method {
	case "aporis.ping":
		writeResult(req.ID, pingResult{
			Name:    pluginName,
			Version: pluginVersion,
			Methods: []string{"aporis.ping", "aporis.sync_memory"},
		})
	case "aporis.sync_memory":
		var params syncParams
		if trimmed := bytes.TrimSpace(req.Params); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			if err := json.Unmarshal(trimmed, &params); err != nil {
				writeError(req.ID, -32602, "sync_memory 参数无效: "+err.Error())
				return
			}
		}
		writeResult(req.ID, handleSync(params))
	default:
		writeError(req.ID, -32601, "未知方法: "+req.Method)
	}
}

func handleSync(params syncParams) syncResult {
	endpoint := strings.TrimSpace(os.Getenv("POWERCONTEXT_URL"))
	if endpoint == "" {
		endpoint = defaultPowerContextURL
	}
	endpoint = strings.TrimRight(endpoint, "/")

	payload := syncPayload{
		Source:        "aporis",
		ExportedAt:    time.Now().UTC().Format(time.RFC3339),
		Endpoint:      endpoint,
		Weaknesses:    params.Weaknesses,
		QuickRefCards: params.QuickRefCards,
	}
	if payload.Weaknesses == nil {
		payload.Weaknesses = []weakness{}
	}
	if payload.QuickRefCards == nil {
		payload.QuickRefCards = []quickRefCard{}
	}

	result := syncResult{
		Endpoint:      endpoint,
		WeaknessCount: len(payload.Weaknesses),
		CardCount:     len(payload.QuickRefCards),
	}

	if params.DryRun {
		result.Skipped = true
		path, err := writeSnapshot(params.TargetDir, payload)
		if err != nil {
			result.Message = fmt.Sprintf("dry_run 已启用，已跳过 PowerContext 同步；写入本地快照失败: %v", err)
			return result
		}
		result.SnapshotPath = path
		result.Message = fmt.Sprintf("dry_run 已启用，已跳过 PowerContext 同步；已写入本地 JSON 快照: %s", path)
		return result
	}

	body, err := json.Marshal(payload)
	if err == nil {
		client := &http.Client{Timeout: 2 * time.Second}
		var req *http.Request
		req, err = http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("User-Agent", "Aporis-Learning-Harness/"+pluginName)
			var resp *http.Response
			resp, err = client.Do(req)
			if err == nil {
				defer resp.Body.Close()
				respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					result.Synced = true
					result.Skipped = false
					reply := truncateRunes(strings.TrimSpace(string(respBody)), 160)
					if reply != "" {
						result.Message = fmt.Sprintf("已同步到 PowerContext: %s (%s)", endpoint, reply)
					} else {
						result.Message = fmt.Sprintf("已同步到 PowerContext: %s", endpoint)
					}
					return result
				}
				err = fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncateRunes(strings.TrimSpace(string(respBody)), 160))
			}
		}
	}

	result.Synced = false
	result.Skipped = true
	path, snapErr := writeSnapshot(params.TargetDir, payload)
	if snapErr != nil {
		result.Message = fmt.Sprintf("PowerContext 不可达(%v)，且写入本地 JSON 快照失败: %v", err, snapErr)
		return result
	}
	result.SnapshotPath = path
	result.Message = fmt.Sprintf("PowerContext 不可达(%v)，已降级为本地 JSON 快照: %s", err, path)
	return result
}

func writeSnapshot(targetDir string, payload syncPayload) (string, error) {
	dir := strings.TrimSpace(targetDir)
	if dir == "" {
		dir = os.TempDir()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "powercontext-snapshot.json")
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", err
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

func writeResult(id json.RawMessage, result any) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	resp := rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
	data, err := json.Marshal(resp)
	if err != nil {
		writeError(id, -32603, "序列化响应失败: "+err.Error())
		return
	}
	_, _ = os.Stdout.Write(append(data, '\n'))
}

func writeError(id json.RawMessage, code int, message string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	resp := rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: message},
	}
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	_, _ = os.Stdout.Write(append(data, '\n'))
}
