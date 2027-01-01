package memory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// SyncConceptCardMarkdown 将概念卡原子写入本地 Obsidian 兼容的 Markdown 镜像。
func SyncConceptCardMarkdown(notesDir string, card ConceptCard, links []ConceptLink, resolveName func(cardID string) string) (string, error) {
	path, err := conceptMarkdownPath(notesDir, card)
	if err != nil {
		return "", err
	}

	course := strings.TrimSpace(card.Course)
	if course == "" {
		course = "通用"
	}
	title := strings.TrimSpace(card.CanonicalName)
	if title == "" {
		title = strings.TrimSpace(card.ID)
	}
	updatedAt := card.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = nowUTC()
	}
	level := normalizeConceptEvidenceLevel(card.EvidenceLevel)

	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "id: %s\n", yamlQuote(card.ID))
	fmt.Fprintf(&b, "title: %s\n", yamlQuote(title))
	fmt.Fprintf(&b, "course: %s\n", yamlQuote(course))
	if len(card.Aliases) == 0 {
		b.WriteString("aliases: []\n")
	} else {
		b.WriteString("aliases:\n")
		for _, alias := range card.Aliases {
			fmt.Fprintf(&b, "  - %s\n", yamlQuote(alias))
		}
	}
	fmt.Fprintf(&b, "evidence_level: %s\n", yamlQuote(string(level)))
	fmt.Fprintf(&b, "last_verified_at: %s\n", yamlQuote(card.LastVerifiedAt))
	fmt.Fprintf(&b, "has_active_pitfall: %t\n", card.HasActivePitfall())
	fmt.Fprintf(&b, "updated_at: %s\n", yamlQuote(formatTime(updatedAt)))
	b.WriteString("---\n\n")

	b.WriteString("## 核心与边界\n\n")
	b.WriteString(nonEmptyOrPlaceholder(card.CoreSummary))
	b.WriteString("\n\n**适用边界**\n\n")
	wroteBoundary := false
	for _, boundary := range card.Boundaries {
		text := singleLine(boundary)
		if text == "" {
			continue
		}
		fmt.Fprintf(&b, "- %s\n", text)
		wroteBoundary = true
	}
	if !wroteBoundary {
		b.WriteString("- （暂无）\n")
	}
	b.WriteString("\n**精准出处**\n\n")
	wroteSource := false
	for _, source := range card.Sources {
		line := formatConceptSource(source)
		if line == "" {
			continue
		}
		fmt.Fprintf(&b, "- %s\n", line)
		wroteSource = true
	}
	if !wroteSource {
		b.WriteString("- （暂无）\n")
	}

	b.WriteString("\n## 我自己的理解\n\n")
	wroteInsight := false
	for _, insight := range card.UserInsights {
		text := strings.Trim(insight.Text, "\r\n")
		if strings.TrimSpace(text) == "" {
			continue
		}
		if wroteInsight {
			b.WriteString("\n")
		}
		for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
			if line == "" {
				b.WriteString(">\n")
			} else {
				fmt.Fprintf(&b, "> %s\n", line)
			}
		}
		wroteInsight = true
	}
	if !wroteInsight {
		b.WriteString("（暂无）\n")
	}

	b.WriteString("\n## 踩过的具体坑与易混点\n\n")
	wrotePitfall := false
	for _, pitfall := range card.Pitfalls {
		desc := singleLine(pitfall.Description)
		if desc == "" {
			desc = "（未填写描述）"
		}
		if pitfall.Resolved {
			if strings.TrimSpace(pitfall.ResolvedAt) != "" {
				fmt.Fprintf(&b, "- [x] %s（解决于 %s）\n", desc, strings.TrimSpace(pitfall.ResolvedAt))
			} else {
				fmt.Fprintf(&b, "- [x] %s（已攻克）\n", desc)
			}
		} else {
			fmt.Fprintf(&b, "- [ ] %s\n", desc)
		}
		wrotePitfall = true
	}
	if !wrotePitfall {
		b.WriteString("- （暂无）\n")
	}

	b.WriteString("\n## 关联概念\n\n")
	wroteLink := false
	seenLinks := map[string]bool{}
	for _, link := range links {
		targetID := ""
		switch {
		case link.FromCardID == card.ID:
			targetID = strings.TrimSpace(link.ToCardID)
		case link.ToCardID == card.ID:
			targetID = strings.TrimSpace(link.FromCardID)
		default:
			continue
		}
		if targetID == "" {
			continue
		}
		relation := normalizeConceptRelationType(link.RelationType)
		key := targetID + "\x00" + string(relation)
		if seenLinks[key] {
			continue
		}
		seenLinks[key] = true
		name := ""
		if resolveName != nil {
			name = strings.TrimSpace(resolveName(targetID))
		}
		if name == "" {
			name = targetID
		}
		name = singleLine(name)
		name = strings.ReplaceAll(name, "[[", "[")
		name = strings.ReplaceAll(name, "]]", "]")
		fmt.Fprintf(&b, "- %s：[[%s]]\n", relationLabel(relation), name)
		wroteLink = true
	}
	if !wroteLink {
		b.WriteString("- （暂无）\n")
	}

	if err := writeFileAtomic(path, []byte(b.String())); err != nil {
		return "", err
	}
	return path, nil
}

// RemoveConceptCardMarkdown 安全校验路径后删除概念卡 Markdown；文件不存在时不报错。
func RemoveConceptCardMarkdown(notesDir, markdownPath string) error {
	if strings.TrimSpace(markdownPath) == "" {
		return nil
	}
	if strings.TrimSpace(notesDir) == "" {
		return errors.New("notesDir 不能为空")
	}
	if !isWithinDir(notesDir, markdownPath) {
		return fmt.Errorf("概念卡 Markdown 路径不在 notesDir 内: %q", markdownPath)
	}
	if !strings.EqualFold(filepath.Ext(markdownPath), ".md") {
		return fmt.Errorf("仅允许删除 Markdown 文件: %q", markdownPath)
	}
	info, err := os.Stat(markdownPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("概念卡 Markdown 路径是目录: %q", markdownPath)
	}
	if err := os.Remove(markdownPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SyncConceptCardAndPersistPath 读取概念卡与关联，渲染 Markdown 并回写 markdown_path。
func SyncConceptCardAndPersistPath(s *Store, notesDir string, cardID string) (string, error) {
	if s == nil {
		return "", errors.New("store 不能为空")
	}
	card, err := s.GetConceptCard(cardID)
	if err != nil {
		return "", err
	}
	links, err := s.ListConceptLinks(cardID)
	if err != nil {
		return "", err
	}
	names := map[string]string{}
	resolve := func(id string) string {
		id = strings.TrimSpace(id)
		if id == "" {
			return ""
		}
		if name, ok := names[id]; ok {
			return name
		}
		target, err := s.GetConceptCard(id)
		if err != nil {
			names[id] = ""
			return ""
		}
		names[id] = target.CanonicalName
		return target.CanonicalName
	}

	path, err := SyncConceptCardMarkdown(notesDir, card, links, resolve)
	if err != nil {
		return "", err
	}
	if err := s.updateConceptCardMarkdownPath(cardID, path); err != nil {
		return "", err
	}
	if old := card.MarkdownPath; old != "" && old != path && isWithinDir(notesDir, old) && strings.EqualFold(filepath.Ext(old), ".md") {
		if err := RemoveConceptCardMarkdown(notesDir, old); err != nil {
			return "", err
		}
	}
	return path, nil
}

func conceptMarkdownPath(notesDir string, card ConceptCard) (string, error) {
	if strings.TrimSpace(notesDir) == "" {
		return "", errors.New("notesDir 不能为空")
	}
	course := strings.TrimSpace(card.Course)
	if course == "" {
		course = "通用"
	}
	name := strings.TrimSpace(card.CanonicalName)
	if name == "" {
		name = strings.TrimSpace(card.ID)
	}
	if name == "" {
		name = "未命名概念"
	}
	path := filepath.Join(notesDir, "concepts", sanitizeSegment(course), sanitizeSegment(name)+".md")
	if !isWithinDir(notesDir, path) {
		return "", fmt.Errorf("概念卡 Markdown 路径越界: %q", path)
	}
	return path, nil
}

func yamlQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				if r <= 0xffff {
					fmt.Fprintf(&b, `\u%04x`, r)
				} else {
					fmt.Fprintf(&b, `\U%08x`, r)
				}
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func singleLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.Join(strings.Fields(s), " ")
}

func formatConceptSource(source ConceptSourceRef) string {
	name := singleLine(source.FileName)
	if name == "" {
		name = singleLine(source.FileID)
	}
	pageRange := singleLine(source.PageRange)
	note := singleLine(source.Note)
	url := singleLine(source.URL)
	sessionID := singleLine(source.SessionID)
	var b strings.Builder
	if name != "" {
		b.WriteString(name)
	}
	if pageRange != "" {
		if b.Len() > 0 {
			b.WriteString(" · ")
		}
		fmt.Fprintf(&b, "第 %s 页", pageRange)
	}
	if note != "" {
		if b.Len() > 0 {
			b.WriteString(" — ")
		}
		b.WriteString(note)
	}
	if url != "" {
		if b.Len() > 0 {
			b.WriteString(" — ")
		}
		b.WriteString(url)
	}
	if sessionID != "" {
		if b.Len() > 0 {
			b.WriteString(" ")
		}
		fmt.Fprintf(&b, "（会话 %s）", sessionID)
	}
	if b.Len() == 0 {
		return ""
	}
	return b.String()
}

func relationLabel(relation ConceptRelationType) string {
	switch normalizeConceptRelationType(relation) {
	case RelationPrerequisite:
		return "前置"
	case RelationContrast:
		return "易混"
	default:
		return "关联"
	}
}
