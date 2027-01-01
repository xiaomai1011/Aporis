package ingest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreManagedFileDeduplicatesAndSurvivesOriginalRemoval(t *testing.T) {
	sourcesDir := filepath.Join(t.TempDir(), "sources")
	originalDir := t.TempDir()
	originalPath := filepath.Join(originalDir, "机器学习讲义.pdf")
	data := []byte("%PDF-1.7\nmanaged file payload\n%%EOF")
	if err := os.WriteFile(originalPath, data, 0o644); err != nil {
		t.Fatalf("写入原始文件失败: %v", err)
	}

	copied, err := StoreManagedFileFromPath(sourcesDir, originalPath, 12)
	if err != nil {
		t.Fatalf("StoreManagedFileFromPath 失败: %v", err)
	}
	sum := sha256.Sum256(data)
	wantHash := hex.EncodeToString(sum[:])
	wantPath := filepath.Join(sourcesDir, wantHash+".pdf")
	if copied.ContentHash != wantHash {
		t.Fatalf("ContentHash 不符: got=%s want=%s", copied.ContentHash, wantHash)
	}
	if copied.OrigName != "机器学习讲义.pdf" {
		t.Fatalf("OrigName 不符: %q", copied.OrigName)
	}
	if copied.StoredPath != wantPath {
		t.Fatalf("StoredPath 不符: got=%s want=%s", copied.StoredPath, wantPath)
	}
	if copied.MIMEType != "application/pdf" || copied.ByteSize != int64(len(data)) || copied.PageCount != 12 {
		t.Fatalf("托管元数据异常: %+v", copied)
	}
	got, err := os.ReadFile(copied.StoredPath)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("托管副本读取异常: len=%d err=%v", len(got), err)
	}

	// 原桌面文件删除后，托管副本仍完整可读。
	if err := os.Remove(originalPath); err != nil {
		t.Fatalf("删除原始文件失败: %v", err)
	}
	got, err = os.ReadFile(copied.StoredPath)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("原件删除后托管副本不可读: len=%d err=%v", len(got), err)
	}

	// 相同内容与扩展名再次托管应幂等复用同一路径，且不产生临时文件。
	again, err := StoreManagedFile(sourcesDir, "副本.PDF", data, 12)
	if err != nil {
		t.Fatalf("重复 StoreManagedFile 失败: %v", err)
	}
	if again.StoredPath != copied.StoredPath || again.ContentHash != copied.ContentHash {
		t.Fatalf("重复托管未复用路径: first=%+v again=%+v", copied, again)
	}
	entries, err := os.ReadDir(sourcesDir)
	if err != nil {
		t.Fatalf("读取托管目录失败: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != wantHash+".pdf" {
		t.Fatalf("托管目录存在重复或临时文件残留: %+v", entries)
	}
}

func TestStoreManagedFileRepairsMismatchedExistingSize(t *testing.T) {
	sourcesDir := t.TempDir()
	data := []byte("complete managed content")
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	target := filepath.Join(sourcesDir, hash+".txt")
	if err := os.WriteFile(target, []byte("broken"), 0o644); err != nil {
		t.Fatalf("写入损坏目标失败: %v", err)
	}

	copied, err := StoreManagedFile(sourcesDir, "notes.TXT", data, 0)
	if err != nil {
		t.Fatalf("StoreManagedFile 修复失败: %v", err)
	}
	if copied.StoredPath != target || copied.MIMEType != "text/plain" {
		t.Fatalf("修复结果异常: %+v", copied)
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("损坏文件未被原子修复: got=%q err=%v", string(got), err)
	}
	entries, _ := os.ReadDir(sourcesDir)
	if len(entries) != 1 || entries[0].Name() != hash+".txt" {
		t.Fatalf("原子替换后残留临时文件: %+v", entries)
	}
}

func TestStoreManagedFileSanitizesExtensionAndPath(t *testing.T) {
	sourcesDir := t.TempDir()
	data := []byte("sanitize payload")

	cases := []struct {
		name     string
		wantExt  string
		wantMIME string
		wantOrig string
	}{
		{name: `..\..\资料.PDF`, wantExt: ".pdf", wantMIME: "application/pdf", wantOrig: "资料.PDF"},
		{name: "notes.MD", wantExt: ".md", wantMIME: "text/markdown", wantOrig: "notes.MD"},
		{name: "CON.PDF", wantExt: ".pdf", wantMIME: "application/pdf", wantOrig: "CON.PDF"},
		{name: "evil.<>:", wantExt: "", wantMIME: "application/octet-stream", wantOrig: "evil.<>:"},
		{name: "archive.TAR?GZ", wantExt: ".targz", wantMIME: "application/octet-stream", wantOrig: "archive.TAR?GZ"},
	}
	for _, tc := range cases {
		copied, err := StoreManagedFile(sourcesDir, tc.name, data, 1)
		if err != nil {
			t.Fatalf("StoreManagedFile(%q) 失败: %v", tc.name, err)
		}
		if copied.OrigName != tc.wantOrig {
			t.Errorf("OrigName(%q) = %q, want %q", tc.name, copied.OrigName, tc.wantOrig)
		}
		wantName := copied.ContentHash + tc.wantExt
		if filepath.Base(copied.StoredPath) != wantName {
			t.Errorf("StoredPath(%q) base = %q, want %q", tc.name, filepath.Base(copied.StoredPath), wantName)
		}
		if copied.MIMEType != tc.wantMIME {
			t.Errorf("MIMEType(%q) = %q, want %q", tc.name, copied.MIMEType, tc.wantMIME)
		}
		if !managedPathWithinDir(sourcesDir, copied.StoredPath) {
			t.Errorf("StoredPath 越出 sourcesDir: %q", copied.StoredPath)
		}
		if strings.ContainsAny(filepath.Base(copied.StoredPath), `<>:"/\|?*`) {
			t.Errorf("StoredPath 仍含非法字符: %q", copied.StoredPath)
		}
	}

	if _, err := StoreManagedFile("", "a.pdf", data, 1); err == nil {
		t.Fatal("空 sourcesDir 应返回错误")
	}
}

func TestStoreManagedFileFromPathMissingFile(t *testing.T) {
	_, err := StoreManagedFileFromPath(t.TempDir(), filepath.Join(t.TempDir(), "missing.pdf"), 1)
	if err == nil {
		t.Fatal("读取不存在的原始文件应返回错误")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("错误应保留 os.ErrNotExist: %v", err)
	}
}
