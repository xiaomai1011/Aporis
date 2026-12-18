package memory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// sanitizeSegment 清理单段路径，移除 Windows 非法字符与首尾点/空格，防止路径穿越。
func sanitizeSegment(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r < 0x20 || r == 0x7f || unicode.IsControl(r) {
			continue
		}
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			continue
		}
		b.WriteRune(r)
	}
	cleaned := strings.Trim(b.String(), ". ")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "uncategorized"
	}
	// 防御性截断过长文件名
	runes := []rune(cleaned)
	if len(runes) > 120 {
		cleaned = strings.TrimRight(string(runes[:120]), ". ")
		if cleaned == "" {
			return "uncategorized"
		}
	}
	// Windows 保留设备名（CON、NUL、COM1…）不能作为文件名，加前缀规避。
	if isWindowsReservedName(cleaned) {
		cleaned = "_" + cleaned
	}
	return cleaned
}

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// isWindowsReservedName 判断名称（忽略后缀）是否为 Windows 保留设备名。
func isWindowsReservedName(name string) bool {
	base := name
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	return windowsReservedNames[strings.ToUpper(strings.TrimSpace(base))]
}

// isWithinDir 判断 targetPath 是否位于 baseDir 内（跨盘符或相对路径逃逸返回 false）。
func isWithinDir(baseDir, targetPath string) bool {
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

// writeFileAtomic 在同目录写临时文件后重命名，Windows 下目标存在时安全覆盖。
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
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
		// Windows 某些文件系统下已存在目标文件时 rename 可能失败，退化为先删后改名。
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

// SyncSessionWeaknessDoc 根据会话当前 active 盲区生成或清理本地 Markdown 盲区文档。
func (s *Store) SyncSessionWeaknessDoc(baseDir, sessionID string) (string, error) {
	sess, err := s.GetSession(sessionID)
	if err != nil {
		return "", err
	}
	active, err := s.ListWeaknesses(WeaknessFilter{SessionID: sessionID, Status: WeaknessActive})
	if err != nil {
		return "", err
	}

	subjectSeg := sanitizeSegment(sess.Subject)
	sessionSeg := sanitizeSegment(sess.ID)
	docPath := filepath.Join(baseDir, "weaknesses", subjectSeg, sessionSeg+".md")

	if len(active) == 0 {
		// 仅删除 baseDir 内的文件，避免异常路径误删外部文件。
		for _, p := range []string{sess.WeaknessDocPath, docPath} {
			if p == "" || !isWithinDir(baseDir, p) {
				continue
			}
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
		}
		if err := s.UpdateSessionWeaknessDocPath(sessionID, ""); err != nil {
			return "", err
		}
		return "", nil
	}

	title := sess.Title
	if title == "" {
		title = sess.ID
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# 盲区清单：%s\n\n", title)
	fmt.Fprintf(&b, "- 会话 ID：`%s`\n", sess.ID)
	fmt.Fprintf(&b, "- 学科：%s\n", sess.Subject)
	fmt.Fprintf(&b, "- 模式：%s\n", sess.Mode)
	fmt.Fprintf(&b, "- 更新时间：%s\n\n", formatTime(nowUTC()))
	for i, w := range active {
		fmt.Fprintf(&b, "## %d. %s\n\n", i+1, w.Title)
		fmt.Fprintf(&b, "- 知识点 ID：`%s`\n", w.KPID)
		fmt.Fprintf(&b, "- 出处：%s\n", w.SourceID)
		fmt.Fprintf(&b, "- 原因：%s\n", w.Reason)
		fmt.Fprintf(&b, "- 提示等级：%d\n", w.HintLevelUsed)
		if w.GaveUp {
			b.WriteString("- 是否放弃：是\n")
		} else {
			b.WriteString("- 是否放弃：否\n")
		}
		fmt.Fprintf(&b, "- 备注：%s\n\n", w.Notes)
	}
	if err := writeFileAtomic(docPath, []byte(b.String())); err != nil {
		return "", err
	}
	if err := s.UpdateSessionWeaknessDocPath(sessionID, docPath); err != nil {
		return "", err
	}
	// 学科变更导致路径变化时，清理旧文件避免陈旧 Markdown 残留。
	if old := sess.WeaknessDocPath; old != "" && old != docPath && isWithinDir(baseDir, old) {
		if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return docPath, nil
}

// ExportQuickRefDoc 将速查卡导出为兼容 Obsidian 的 Markdown 文件。
func (s *Store) ExportQuickRefDoc(baseDir string, card QuickRefCard) (string, error) {
	subjectSeg := sanitizeSegment(card.Subject)
	idSeg := sanitizeSegment(card.ID)
	docPath := filepath.Join(baseDir, "quickref", subjectSeg, idSeg+".md")

	updatedAt := card.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = nowUTC()
	}
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "id: %q\n", card.ID)
	fmt.Fprintf(&b, "subject: %q\n", card.Subject)
	fmt.Fprintf(&b, "source_id: %q\n", card.SourceID)
	fmt.Fprintf(&b, "revision: %d\n", card.Revision)
	fmt.Fprintf(&b, "updated_at: %q\n", formatTime(updatedAt))
	b.WriteString("---\n\n")
	fmt.Fprintf(&b, "# %s\n\n", card.Title)
	b.WriteString("## 核心定义\n\n")
	b.WriteString(nonEmptyOrPlaceholder(card.Summary))
	b.WriteString("\n\n## 常见坑点\n\n")
	b.WriteString(nonEmptyOrPlaceholder(card.Pitfalls))
	b.WriteString("\n\n## 易混对比\n\n")
	b.WriteString(nonEmptyOrPlaceholder(card.Comparisons))
	b.WriteString("\n\n## 参考来源\n\n")
	if len(card.Citations) == 0 {
		b.WriteString("- （暂无）\n")
	} else {
		for _, c := range card.Citations {
			label := c.Label
			if label == "" {
				label = c.SourceID
			}
			if c.URL != "" {
				fmt.Fprintf(&b, "- [%s](%s)", label, c.URL)
			} else {
				fmt.Fprintf(&b, "- %s", label)
			}
			if c.Locator != "" {
				fmt.Fprintf(&b, " — %s", c.Locator)
			}
			if c.SourceID != "" {
				fmt.Fprintf(&b, "（来源 `%s`）", c.SourceID)
			}
			b.WriteString("\n")
		}
	}
	if err := writeFileAtomic(docPath, []byte(b.String())); err != nil {
		return "", err
	}
	return docPath, nil
}

func nonEmptyOrPlaceholder(s string) string {
	if strings.TrimSpace(s) == "" {
		return "（暂无）"
	}
	return s
}
