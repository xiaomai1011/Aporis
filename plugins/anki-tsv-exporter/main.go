package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	pluginName    = "anki-tsv-exporter"
	pluginVersion = "0.1.0"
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

type weakness struct {
	ID      string `json:"ID"`
	KPID    string `json:"KPID"`
	Subject string `json:"Subject"`
	Title   string `json:"Title"`
	Reason  string `json:"Reason"`
	Notes   string `json:"Notes"`
	Status  string `json:"Status"`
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
	Subject     string     `json:"Subject"`
	Title       string     `json:"Title"`
	Summary     string     `json:"Summary"`
	Pitfalls    string     `json:"Pitfalls"`
	Comparisons string     `json:"Comparisons"`
	Citations   []citation `json:"Citations"`
}

type exportParams struct {
	OutputPath    string         `json:"output_path"`
	QuickRefCards []quickRefCard `json:"quick_ref_cards"`
	Weaknesses    []weakness     `json:"weaknesses"`
}

type exportResult struct {
	OutputPath    string `json:"output_path"`
	CardCount     int    `json:"card_count"`
	QuickRefCount int    `json:"quick_ref_count"`
	WeaknessCount int    `json:"weakness_count"`
	Bytes         int    `json:"bytes"`
	Message       string `json:"message"`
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
			Methods: []string{"aporis.ping", "aporis.export"},
		})
	case "aporis.export":
		var params exportParams
		if trimmed := bytes.TrimSpace(req.Params); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			if err := json.Unmarshal(trimmed, &params); err != nil {
				writeError(req.ID, -32602, "export 参数无效: "+err.Error())
				return
			}
		}
		result, err := handleExport(params)
		if err != nil {
			writeError(req.ID, -32000, err.Error())
			return
		}
		writeResult(req.ID, result)
	default:
		writeError(req.ID, -32601, "未知方法: "+req.Method)
	}
}

func handleExport(params exportParams) (exportResult, error) {
	outPath := strings.TrimSpace(params.OutputPath)
	if outPath == "" {
		return exportResult{}, errors.New("output_path 不能为空")
	}

	var b strings.Builder
	quickCount := 0
	for _, card := range params.QuickRefCards {
		front := strings.TrimSpace(card.Title)
		if front == "" {
			front = strings.TrimSpace(card.KPID)
		}
		if front == "" {
			front = strings.TrimSpace(card.ID)
		}
		if front == "" {
			front = "速查卡"
		}
		b.WriteString(escapeTSVField(front))
		b.WriteByte('\t')
		b.WriteString(escapeTSVField(buildCardBack(card)))
		b.WriteByte('\n')
		quickCount++
	}

	weaknessCount := 0
	for _, w := range params.Weaknesses {
		status := strings.ToLower(strings.TrimSpace(w.Status))
		if status != "" && status != "active" {
			continue
		}
		front := strings.TrimSpace(w.Title)
		if front == "" {
			front = strings.TrimSpace(w.KPID)
		}
		if front == "" {
			front = strings.TrimSpace(w.ID)
		}
		if front == "" {
			front = "学习盲区"
		}
		b.WriteString(escapeTSVField("盲区：" + front))
		b.WriteByte('\t')
		b.WriteString(escapeTSVField(buildWeaknessBack(w)))
		b.WriteByte('\n')
		weaknessCount++
	}

	dir := filepath.Dir(outPath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return exportResult{}, fmt.Errorf("创建导出目录失败: %w", err)
		}
	}
	content := b.String()
	if err := os.WriteFile(outPath, []byte(content), 0o644); err != nil {
		return exportResult{}, fmt.Errorf("写入 Anki TSV 失败: %w", err)
	}
	total := quickCount + weaknessCount
	return exportResult{
		OutputPath:    outPath,
		CardCount:     total,
		QuickRefCount: quickCount,
		WeaknessCount: weaknessCount,
		Bytes:         len(content),
		Message:       fmt.Sprintf("已导出 %d 张卡片到 %s", total, outPath),
	}, nil
}

// escapeTSVField 转义制表符与换行，确保每条记录始终是严格的“正面\t背面”两列。
func escapeTSVField(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\t", "\\t")
	s = strings.ReplaceAll(s, "\n", "\\n")
	return s
}

func buildCardBack(card quickRefCard) string {
	var parts []string
	if s := strings.TrimSpace(card.Summary); s != "" {
		parts = append(parts, s)
	}
	if s := strings.TrimSpace(card.Pitfalls); s != "" {
		parts = append(parts, "易错点："+s)
	}
	if s := strings.TrimSpace(card.Comparisons); s != "" {
		parts = append(parts, "对比："+s)
	}
	if len(card.Citations) > 0 {
		var refs []string
		for _, ref := range card.Citations {
			label := strings.TrimSpace(ref.Label)
			if label == "" {
				label = strings.TrimSpace(ref.Locator)
			}
			if label == "" {
				label = strings.TrimSpace(ref.URL)
			}
			if label != "" {
				refs = append(refs, label)
			}
		}
		if len(refs) > 0 {
			parts = append(parts, "出处："+strings.Join(refs, "；"))
		}
	}
	return strings.Join(parts, "\n")
}

func buildWeaknessBack(w weakness) string {
	var parts []string
	if s := strings.TrimSpace(w.Reason); s != "" {
		parts = append(parts, "原因："+s)
	}
	if s := strings.TrimSpace(w.Notes); s != "" {
		parts = append(parts, "笔记："+s)
	}
	if s := strings.TrimSpace(w.Subject); s != "" {
		parts = append(parts, "学科："+s)
	}
	if len(parts) == 0 {
		parts = append(parts, "待复习盲区")
	}
	return strings.Join(parts, "\n")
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
