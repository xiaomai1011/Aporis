package studio

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	uisystem "github.com/xiaomai1011/Aporis/desktop/ui_system"
)

//go:embed assets
var embeddedAssets embed.FS

// Server serves the embedded Studio WebView assets (PDF.js, KaTeX, tokens.json,
// HTML/CSS/JS) and registered managed PDF files strictly on 127.0.0.1:<random>
// behind a constant-time verified random 128-bit hex token.
type Server struct {
	token   string
	origin  string
	ln      net.Listener
	srv     *http.Server
	assets  fs.FS

	mu    sync.RWMutex
	files map[string]string
}

// NewServer starts the token-protected local loopback Studio server.
func NewServer() (*Server, error) {
	tok := make([]byte, 16)
	if _, err := rand.Read(tok); err != nil {
		return nil, fmt.Errorf("studio: generate token: %w", err)
	}
	sub, err := fs.Sub(embeddedAssets, "assets")
	if err != nil {
		return nil, fmt.Errorf("studio: open embedded assets: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("studio: listen loopback: %w", err)
	}
	s := &Server{
		token:  hex.EncodeToString(tok),
		origin: "http://" + ln.Addr().String(),
		ln:     ln,
		assets: sub,
		files:  map[string]string{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/s/", s.handleStudio)
	s.srv = &http.Server{Handler: mux}
	go func() {
		_ = s.srv.Serve(ln)
	}()
	return s, nil
}

// Origin returns "http://127.0.0.1:<port>" for MyGo PageOptions.TrustedOrigins.
func (s *Server) Origin() string {
	if s == nil {
		return ""
	}
	return s.origin
}

// StudioURL returns the entry URL for the single persistent Studio WebView.
func (s *Server) StudioURL(dark bool) string {
	return s.StudioURLWithChrome(dark, false)
}

// StudioURLWithChrome returns the entry URL for the Studio WebView.
// When nativeChrome is true, the embedded HTML defers its header bar to MyGo's unified native top bar.
func (s *Server) StudioURLWithChrome(dark bool, nativeChrome bool) string {
	if s == nil {
		return ""
	}
	mode := "light"
	if dark {
		mode = "dark"
	}
	if nativeChrome {
		return fmt.Sprintf("%s/s/%s/index.html?theme=%s&chrome=native", s.origin, s.token, mode)
	}
	return fmt.Sprintf("%s/s/%s/index.html?theme=%s", s.origin, s.token, mode)
}

// RegisterPDF validates and registers a local regular .pdf file under fileID,
// returning its token-protected loopback URL.
func (s *Server) RegisterPDF(fileID, filePath string) string {
	if s == nil {
		return ""
	}
	fileID = strings.TrimSpace(fileID)
	filePath = strings.TrimSpace(filePath)
	if fileID == "" || !isLocalPDF(filePath) {
		if fileID != "" {
			s.mu.Lock()
			delete(s.files, fileID)
			s.mu.Unlock()
		}
		return ""
	}
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		absPath = filepath.Clean(filePath)
	}
	s.mu.Lock()
	s.files[fileID] = absPath
	s.mu.Unlock()
	return fmt.Sprintf("%s/s/%s/pdf/%s", s.origin, s.token, url.PathEscape(fileID))
}

// PDFURL returns the registered URL for fileID, or empty string if unregistered.
func (s *Server) PDFURL(fileID string) string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	_, ok := s.files[strings.TrimSpace(fileID)]
	s.mu.RUnlock()
	if !ok {
		return ""
	}
	return fmt.Sprintf("%s/s/%s/pdf/%s", s.origin, s.token, url.PathEscape(strings.TrimSpace(fileID)))
}

func isLocalPDF(p string) bool {
	if p == "" || !strings.EqualFold(filepath.Ext(p), ".pdf") {
		return false
	}
	info, err := os.Stat(p)
	return err == nil && !info.IsDir() && info.Mode().IsRegular()
}

func (s *Server) handleStudio(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/s/")
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		http.NotFound(w, r)
		return
	}
	tok := rest[:slash]
	if subtle.ConstantTimeCompare([]byte(tok), []byte(s.token)) != 1 {
		http.NotFound(w, r)
		return
	}
	rel := rest[slash+1:]
	if strings.HasPrefix(rel, "pdf/") {
		s.servePDF(w, r, strings.TrimPrefix(rel, "pdf/"))
		return
	}
	if rel == "tokens.json" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(uisystem.TokensJSON())
		return
	}
	s.serveAsset(w, r, rel)
}

func (s *Server) servePDF(w http.ResponseWriter, r *http.Request, rawID string) {
	if rawID == "" || strings.Contains(rawID, "/") {
		http.NotFound(w, r)
		return
	}
	fileID, err := url.PathUnescape(rawID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	filePath, ok := s.files[fileID]
	s.mu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filePath)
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
	http.ServeContent(w, r, filepath.Base(filePath), info.ModTime(), f)
}

func (s *Server) serveAsset(w http.ResponseWriter, r *http.Request, rel string) {
	clean := path.Clean("/" + rel)
	clean = strings.TrimPrefix(clean, "/")
	if clean == "" || clean == "." {
		clean = "index.html"
	}
	data, err := fs.ReadFile(s.assets, clean)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ct := mime.TypeByExtension(path.Ext(clean))
	switch strings.ToLower(path.Ext(clean)) {
	case ".js":
		ct = "application/javascript; charset=utf-8"
	case ".css":
		ct = "text/css; charset=utf-8"
	case ".html":
		ct = "text/html; charset=utf-8"
	case ".woff2":
		ct = "font/woff2"
	case ".json":
		ct = "application/json; charset=utf-8"
	}
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(data)
}

// Close gracefully shuts down the HTTP server and TCP listener.
func (s *Server) Close() error {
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
