package main

import (
	"fmt"
	"strings"

	hctx "github.com/xiaomai1011/Aporis/core/context"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

// Index only completed sessions. No network request and no Busy indicator.
// A slow rebuild cannot restore a notebook item edited in the meantime.
func (s *AppState) rebuildCourseMemory() {
	s.digestEpoch++
	s.digest = nil
	if s.harness == nil || s.ActiveSession == nil || s.ctx == nil || s.ctx.Err() != nil {
		return
	}
	epoch, session, h, ctx := s.digestEpoch, s.ActiveSession.ID, s.harness, s.ctx
	ids := s.courseScope()
	if len(ids) == 0 {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if ctx.Err() != nil {
			return
		}
		entries, err := h.Store().Notebook(ids)
		if err != nil || ctx.Err() != nil {
			return
		}
		past := entries[:0]
		for _, e := range entries {
			if e.SessionID != session {
				past = append(past, e)
			}
		}
		index := memory.BuildCourseDigest(past)
		if ctx.Err() != nil {
			return
		}
		s.postUI(func() {
			if s.digestEpoch == epoch && s.harness == h && s.ActiveSession != nil && s.ActiveSession.ID == session {
				s.digest = index
			}
		})
	}()
}

func (s *AppState) courseScope() []string {
	src, ok := findSource(s.Sources, s.SelectedSourceID)
	if !ok {
		return nil
	}
	if name := s.courseName(src); name != "" {
		var ids []string
		for _, x := range s.courseSourcesFor(name) {
			ids = append(ids, x.ID)
		}
		return ids
	}
	return []string{src.ID}
}

func (s *AppState) previousLessons(target memory.LearningTarget, q string) []hctx.Turn {
	if s.ActiveSession == nil || s.harness == nil || s.digest == nil || s.deskBlocked() || target.SourceID != s.SelectedSourceID {
		return nil
	}
	if courseContextRestricted(q) {
		return nil
	}
	if _, _, otherPage := s.courseOtherPageRequest(q); otherPage {
		return nil
	}
	if !courseHasAny(q, "这门课", "这门课程", "之前", "上次", "上回", "昨天", "上节", "以前", "跨章节", "联系起来", "对照", "对比", "回顾", "之前学过", "前面学过") ||
		courseHasAny(q, "不要引用", "不要回顾", "不用回顾", "不参考", "不要参考", "不要联系", "别提", "不要用", "只看当前", "不要用到", "别用", "不需要回顾", "不回顾", "新对话") {
		return nil
	}
	// An independent, empty conversation starts without history until the
	// learner explicitly requests earlier sessions within the course.
	if !s.hasCurrentStudyContext() && !courseHasAny(q, "这门课", "上节课", "昨天", "上次的对话", "之前的对话") {
		return nil
	}
	if _, ok := s.resolveCourseReference(q); ok {
		return nil
	}
	ids := s.courseScope()
	if len(ids) == 0 {
		return nil
	}
	var refs []hctx.Turn
	for _, e := range s.digest.Recall(ids, s.ActiveSession.ID, target.ID, q, 2) {
		if s.desk.excluded[e.ID] || e.Disabled || e.SessionID == s.ActiveSession.ID {
			continue
		}
		current, err := s.harness.GetLearningTarget(e.TargetID)
		if err != nil || current.SourceID != e.SourceID || current.SemanticVersion != e.Version || current.MergedIntoID != "" || current.Status == memory.TargetArchived || current.Status == memory.TargetMerged {
			continue
		}
		note := fmt.Sprintf("【同课旧对话 · %s · %s · %s】学生原话：%s", e.SourceTitle, e.Locator, e.TargetTitle, courseClipRunes(e.Question, 160))
		if e.Correction != "" {
			note += "\n学生更正（优先）：" + courseClipRunes(e.Correction, 160)
		}
		if e.Later != "" && !e.Resolved && !s.reviewDeferred(e.ID) {
			note += "\n待继续：" + courseClipRunes(e.Later, 90)
		}
		note += "\n老师讲过：" + courseClipRunes(firstNonEmptyString(e.Explanation, e.Reply), 135)
		refs = append(refs, hctx.Turn{Role: llm.RoleAssistant, Content: note})
	}
	return refs
}

func (s *AppState) reviewPrompt(q string) string {
	if !courseHasAny(q, "复习", "回顾", "待办", "温习") || courseContextRestricted(q) || s.harness == nil || s.deskBlocked() {
		return ""
	}
	ids := s.courseScope()
	if len(ids) == 0 {
		return ""
	}
	rows, err := s.harness.Store().Notebook(ids)
	if err != nil {
		return ""
	}
	s.orderReview(rows)
	var list []string
	for _, e := range rows {
		if e.Later == "" || e.Resolved || e.Disabled || s.reviewDeferred(e.ID) {
			continue
		}
		list = append(list, fmt.Sprintf("《%s》%s  %s", e.SourceTitle, e.Locator, courseClipRunes(e.Later, 110)))
		if len(list) == 3 {
			break
		}
	}
	return strings.Join(list, "\n")
}
