package ingest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// ManagedFileCopy 描述一份按内容哈希托管到本地 sources 目录的原件副本。
type ManagedFileCopy struct {
	ContentHash string
	OrigName    string
	StoredPath  string
	MIMEType    string
	ByteSize    int64
	PageCount   int
}

// StoreManagedFile 将原始文件字节按 SHA-256 去重原子写入 sourcesDir/<sha256><ext>。
// 若目标文件已存在且大小一致则直接复用（幂等）；扩展名规范化为小写并过滤非法字符。
func StoreManagedFile(sourcesDir, origName string, data []byte, pageCount int) (ManagedFileCopy, error) {
	dir := strings.TrimSpace(sourcesDir)
	if dir == "" {
		return ManagedFileCopy{}, errors.New("托管目录不能为空")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ManagedFileCopy{}, fmt.Errorf("创建托管目录失败: %w", err)
	}

	cleanName := managedBaseName(origName)
	ext := sanitizeManagedExtension(cleanName)
	hash := sha256Hex(data)
	storedPath := filepath.Join(dir, hash+ext)
	if !managedPathWithinDir(dir, storedPath) {
		return ManagedFileCopy{}, fmt.Errorf("托管文件路径越界: %q", storedPath)
	}

	info, statErr := os.Stat(storedPath)
	switch {
	case statErr == nil:
		if info.IsDir() {
			return ManagedFileCopy{}, fmt.Errorf("托管目标路径是目录: %q", storedPath)
		}
		if info.Size() != int64(len(data)) {
			if err := writeManagedFileAtomic(storedPath, data); err != nil {
				return ManagedFileCopy{}, fmt.Errorf("原子写入托管文件失败: %w", err)
			}
		}
	case errors.Is(statErr, os.ErrNotExist):
		if err := writeManagedFileAtomic(storedPath, data); err != nil {
			return ManagedFileCopy{}, fmt.Errorf("原子写入托管文件失败: %w", err)
		}
	default:
		return ManagedFileCopy{}, fmt.Errorf("检查托管文件失败: %w", statErr)
	}

	return ManagedFileCopy{
		ContentHash: hash,
		OrigName:    cleanName,
		StoredPath:  storedPath,
		MIMEType:    managedMIMEType(ext),
		ByteSize:    int64(len(data)),
		PageCount:   pageCount,
	}, nil
}

// StoreManagedFileFromPath 读取本地路径并调用 StoreManagedFile。
func StoreManagedFileFromPath(sourcesDir, path string, pageCount int) (ManagedFileCopy, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return ManagedFileCopy{}, fmt.Errorf("读取待托管文件失败: %w", err)
	}
	return StoreManagedFile(sourcesDir, managedBaseName(path), data, pageCount)
}

func managedBaseName(name string) string {
	normalized := strings.ReplaceAll(strings.TrimSpace(name), `\`, `/`)
	base := filepath.Base(normalized)
	if base == "." || base == string(filepath.Separator) || base == "/" {
		return ""
	}
	return base
}

func sanitizeManagedExtension(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == "" {
		return ""
	}
	var b strings.Builder
	b.WriteByte('.')
	for _, r := range ext[1:] {
		if unicode.IsControl(r) {
			continue
		}
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*', '.', ' ':
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '+' {
			b.WriteRune(unicode.ToLower(r))
		}
	}
	if b.Len() <= 1 {
		return ""
	}
	runes := []rune(b.String())
	if len(runes) > 33 {
		runes = runes[:33]
	}
	cleaned := strings.TrimRight(string(runes), ".")
	if cleaned == "." || cleaned == "" {
		return ""
	}
	return cleaned
}

func managedMIMEType(ext string) string {
	switch strings.ToLower(ext) {
	case ".pdf":
		return "application/pdf"
	case ".md", ".markdown", ".mdx":
		return "text/markdown"
	case ".txt", ".rst", ".org", ".log":
		return "text/plain"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".doc":
		return "application/msword"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".svg":
		return "image/svg+xml"
	case ".json":
		return "application/json"
	case ".csv":
		return "text/csv"
	case ".html", ".htm":
		return "text/html"
	case ".xml":
		return "application/xml"
	case ".zip":
		return "application/zip"
	case ".go", ".py", ".rs", ".ts", ".tsx", ".js", ".jsx", ".java", ".c", ".h",
		".cpp", ".hpp", ".cc", ".cs", ".rb", ".php", ".sh", ".ps1", ".sql",
		".yaml", ".yml", ".toml", ".css":
		return "text/plain"
	default:
		return "application/octet-stream"
	}
}

func managedPathWithinDir(baseDir, targetPath string) bool {
	baseAbs, err := filepath.Abs(baseDir)
	if err != nil {
		return false
	}
	targetAbs, err := filepath.Abs(targetPath)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func writeManagedFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".managed-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		if _, statErr := os.Stat(path); statErr == nil {
			if rmErr := os.Remove(path); rmErr == nil {
				if err = os.Rename(tmpName, path); err == nil {
					return nil
				}
			}
		}
		cleanup()
		return err
	}
	return nil
}
