package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// tools/build-windows.go enables the embedded viewer only after installing
// the MyGo v0.11.1 WebView2 cleanup. Plain Windows builds use the OS reader.
var webViewCleanup string

func embeddedPDFEnabled() bool {
	return runtime.GOOS != "windows" || webViewCleanup == "enabled"
}

// pdfPreviewServer 仅监听本机回环地址，用随机令牌保护原课件 PDF 文件访问。
type pdfPreviewServer struct {
	token   string
	baseURL string
	ln      net.Listener
	srv     *http.Server

	mu    sync.RWMutex
	files map[string]string
}

func newPDFPreviewServer() (*pdfPreviewServer, error) {
	tok := make([]byte, 16)
	if _, err := rand.Read(tok); err != nil {
		return nil, fmt.Errorf("生成 PDF 预览令牌失败: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("启动 PDF 预览服务失败: %w", err)
	}
	s := &pdfPreviewServer{
		token:   hex.EncodeToString(tok),
		baseURL: "http://" + ln.Addr().String(),
		ln:      ln,
		files:   map[string]string{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/pdf/", s.handlePDF)
	s.srv = &http.Server{Handler: mux}
	go func() {
		_ = s.srv.Serve(ln)
	}()
	return s, nil
}

// isLocalPDFFile 校验路径指向真实存在的 .pdf 常规文件。
func isLocalPDFFile(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	if !strings.EqualFold(filepath.Ext(path), ".pdf") {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode().IsRegular()
}

// Register 校验并登记 sourceID 对应的本地 PDF 文件，返回该文件的基础访问 URL。
func (s *pdfPreviewServer) Register(sourceID, filePath string) string {
	if s == nil {
		return ""
	}
	sourceID = strings.TrimSpace(sourceID)
	filePath = strings.TrimSpace(filePath)
	if sourceID == "" || !isLocalPDFFile(filePath) {
		if sourceID != "" {
			s.mu.Lock()
			delete(s.files, sourceID)
			s.mu.Unlock()
		}
		return ""
	}
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		absPath = filepath.Clean(filePath)
	}
	s.mu.Lock()
	if s.files == nil {
		s.files = map[string]string{}
	}
	s.files[sourceID] = absPath
	s.mu.Unlock()
	return fmt.Sprintf("%s/pdf/%s/%s", s.baseURL, s.token, url.PathEscape(sourceID))
}

// URLFor 返回已注册 sourceID 的带页码定位 URL；未注册时返回空字符串。
func (s *pdfPreviewServer) URLFor(sourceID string, page int) string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	_, ok := s.files[sourceID]
	s.mu.RUnlock()
	if !ok {
		return ""
	}
	if page <= 0 {
		page = 1
	}
	return fmt.Sprintf("%s/pdf/%s/%s?p=%d#page=%d", s.baseURL, s.token, url.PathEscape(sourceID), page, page)
}

func (s *pdfPreviewServer) handlePDF(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	const prefix = "/pdf/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		http.NotFound(w, r)
		return
	}
	tokenPart := rest[:slash]
	rawID := rest[slash+1:]
	if subtle.ConstantTimeCompare([]byte(tokenPart), []byte(s.token)) != 1 {
		http.NotFound(w, r)
		return
	}
	if rawID == "" || strings.Contains(rawID, "/") {
		http.NotFound(w, r)
		return
	}
	sourceID, err := url.PathUnescape(rawID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	path, ok := s.files[sourceID]
	s.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", "inline")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, filepath.Base(path), info.ModTime(), f)
}

// Close 优雅关闭 HTTP 服务与监听器。
func (s *pdfPreviewServer) Close() error {
	if s == nil {
		return nil
	}
	var firstErr error
	if s.srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := s.srv.Shutdown(ctx)
		cancel()
		if err != nil {
			_ = s.srv.Close()
			if !errors.Is(err, http.ErrServerClosed) {
				firstErr = err
			}
		}
	}
	if s.ln != nil {
		if err := s.ln.Close(); err != nil && firstErr == nil && !errors.Is(err, net.ErrClosed) {
			firstErr = err
		}
	}
	return firstErr
}
