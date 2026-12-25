package main

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func seedLongChatConversation(t *testing.T, st *AppState, turns int) {
	t.Helper()
	importCourseTestMaterial(t, st, "knn_notes.md", "# KNN 笔记\n\nK 近邻算法依赖距离度量，因此标准化非常关键。")
	for i := 1; i <= turns; i++ {
		body := strings.Repeat(fmt.Sprintf("这是第 %d 轮详细讲解内容，用于拉长上下文以便测试鼠标滚轮上下滚动。\n\n", i), 4)
		if i == turns-1 {
			body += "```python\nx_norm = (x - mean) / std\nprint(x_norm)\n```\n\n"
		}
		st.Messages = append(st.Messages,
			ChatMessage{
				Role:      "user",
				StudyID:   fmt.Sprintf("study-u-%d", i),
				Timestamp: fmt.Sprintf("2026-12-25 10:%02d:00", i),
				Body:      fmt.Sprintf("第 %d 轮问题：请解释 KNN 标准化第 %d 个细节。", i, i),
			},
			ChatMessage{
				Role:      "tutor",
				StudyID:   fmt.Sprintf("study-t-%d", i),
				Timestamp: fmt.Sprintf("2026-12-25 10:%02d:10", i),
				Title:     "老师",
				Body:      body,
			},
		)
	}
}

func TestWorkbenchChatWheelScrollUpDownAndRebound(t *testing.T) {
	st, _ := newHeadlessState(t)
	seedLongChatConversation(t, st, 16)

	tt := newHeadlessTester(t, st, false)
	tt.Frame()
	if wbChatScroll.MaxY <= 200 {
		t.Fatalf("expected scrollable chat stream (MaxY > 200), got MaxY=%v", wbChatScroll.MaxY)
	}
	maxY := wbChatScroll.MaxY
	if math.Abs(float64(wbChatScroll.Y-maxY)) > 2 {
		t.Fatalf("expected initial chat stream pinned to bottom: Y=%v MaxY=%v", wbChatScroll.Y, maxY)
	}

	cx, cy := float32(840), float32(400)
	tt.Move(cx, cy)

	// 1. Mouse wheel UP from bottom must glide upward smoothly (never cancelled on frame 0).
	tt.Wheel(cx, cy, 0, -120)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-(maxY-120))) > 2 {
		t.Fatalf("first wheel UP from bottom failed: got Y=%v want ~%v (MaxY=%v)", wbChatScroll.Y, maxY-120, wbChatScroll.MaxY)
	}

	// Extra idle frames must not snap scroll back to bottom.
	tt.Frame()
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-(maxY-120))) > 2 {
		t.Fatalf("idle frames snapped chat scroll back: got Y=%v want ~%v", wbChatScroll.Y, maxY-120)
	}

	// Multiple consecutive wheel UP notches accumulate cleanly.
	for i := 0; i < 4; i++ {
		tt.Wheel(cx, cy, 0, -99)
		tt.Advance(40 * time.Millisecond)
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	midY := wbChatScroll.Y
	wantMidY := maxY - 120 - 4*99
	if math.Abs(float64(midY-wantMidY)) > 3 {
		t.Fatalf("multi-notch wheel UP mismatch: got Y=%v want ~%v", midY, wantMidY)
	}

	// 2. Mouse wheel DOWN moves back toward bottom, including reaching exact MaxY.
	tt.Wheel(cx, cy, 0, 120)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-(midY+120))) > 2 {
		t.Fatalf("wheel DOWN failed: got Y=%v want ~%v", wbChatScroll.Y, midY+120)
	}

	// Scroll all the way back to exact bottom.
	for i := 0; i < 8; i++ {
		tt.Wheel(cx, cy, 0, 120)
	}
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-wbChatScroll.MaxY)) > 1 {
		t.Fatalf("expected return to exact bottom: Y=%v MaxY=%v", wbChatScroll.Y, wbChatScroll.MaxY)
	}

	// 3. Reaching exact bottom must NOT trap the mouse wheel again: immediate wheel UP works.
	tt.Wheel(cx, cy, 0, -150)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-(wbChatScroll.MaxY-150))) > 2 {
		t.Fatalf("wheel UP immediately after reaching bottom failed: got Y=%v want ~%v", wbChatScroll.Y, wbChatScroll.MaxY-150)
	}

	// 4. Scrolling over empty side margin outside the 780px centered column also scrolls the stream.
	marginX, marginY := float32(280), float32(400)
	tt.Move(marginX, marginY)
	beforeMargin := wbChatScroll.Y
	tt.Wheel(marginX, marginY, 0, -99)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-(beforeMargin-99))) > 2 {
		t.Fatalf("wheel UP over side margin failed: got Y=%v want ~%v", wbChatScroll.Y, beforeMargin-99)
	}
}

func TestWorkbenchChatWheelFollowsNewContentOnlyWhenPinned(t *testing.T) {
	st, _ := newHeadlessState(t)
	seedLongChatConversation(t, st, 14)

	tt := newHeadlessTester(t, st, false)
	tt.Frame()
	cx, cy := float32(840), float32(400)
	tt.Move(cx, cy)

	// 1. Scroll up to read history; incoming streaming chunks and final reply must NOT yank back to bottom.
	for i := 0; i < 5; i++ {
		tt.Wheel(cx, cy, 0, -120)
	}
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	readingY := wbChatScroll.Y
	if readingY >= wbChatScroll.MaxY-400 {
		t.Fatalf("setup failed to scroll up enough: Y=%v MaxY=%v", readingY, wbChatScroll.MaxY)
	}

	st.Busy = true
	st.BusyLabel = "正在生成回答…"
	st.StreamingText = strings.Repeat("正在流式输出的回复段落，学生此时正在上翻看历史消息。\n\n", 8)
	tt.Frame()
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-readingY)) > 2 {
		t.Fatalf("streaming yanked scrolled-up user to bottom: got Y=%v want ~%v (MaxY=%v)", wbChatScroll.Y, readingY, wbChatScroll.MaxY)
	}

	// Wheel scrolling while Busy (pulse dot animating) must still work smoothly.
	tt.Wheel(cx, cy, 0, -99)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-(readingY-99))) > 2 {
		t.Fatalf("wheel UP while Busy failed: got Y=%v want ~%v", wbChatScroll.Y, readingY-99)
	}
	readingY = wbChatScroll.Y

	// Finishing stream and appending tutor reply must still keep scrolled-up user in place.
	st.Busy = false
	st.BusyLabel = ""
	st.StreamingText = ""
	st.Messages = append(st.Messages, ChatMessage{
		Role:      "tutor",
		Timestamp: "2026-12-25 10:50:00",
		Title:     "老师",
		Body:      strings.Repeat("最终落盘的完整老师回复，学生仍在上翻查看旧消息。\n\n", 8),
	})
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-readingY)) > 2 {
		t.Fatalf("final reply yanked scrolled-up user: got Y=%v want ~%v (MaxY=%v)", wbChatScroll.Y, readingY, wbChatScroll.MaxY)
	}

	// 2. Scroll back down to bottom; subsequent streaming & new messages MUST auto-follow bottom.
	for i := 0; i < 12; i++ {
		tt.Wheel(cx, cy, 0, 120)
	}
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-wbChatScroll.MaxY)) > 2 {
		t.Fatalf("failed to return to bottom: Y=%v MaxY=%v", wbChatScroll.Y, wbChatScroll.MaxY)
	}
	prevMaxY := wbChatScroll.MaxY

	st.StreamingText = strings.Repeat("贴底状态下的新流式内容，应该自动跟随到最新底部。\n\n", 10)
	tt.Frame()
	tt.Frame()
	if wbChatScroll.MaxY <= prevMaxY+50 {
		t.Fatalf("expected streaming text to increase MaxY: prev=%v now=%v", prevMaxY, wbChatScroll.MaxY)
	}
	if math.Abs(float64(wbChatScroll.Y-wbChatScroll.MaxY)) > 2 {
		t.Fatalf("pinned chat did not follow new streaming text: Y=%v MaxY=%v", wbChatScroll.Y, wbChatScroll.MaxY)
	}

	// Immediately after auto-following to the new bottom, mouse wheel UP must work on the first notch!
	newMaxY := wbChatScroll.MaxY
	tt.Wheel(cx, cy, 0, -120)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-(newMaxY-120))) > 2 {
		t.Fatalf("wheel UP right after auto-follow failed: got Y=%v want ~%v (MaxY=%v)", wbChatScroll.Y, newMaxY-120, wbChatScroll.MaxY)
	}
}

func TestWorkbenchChatSubmitBannerRightPanelAndJumpScroll(t *testing.T) {
	st, _ := newHeadlessState(t)
	seedLongChatConversation(t, st, 14)

	tt := newHeadlessTester(t, st, false)
	tt.Frame()
	cx, cy := float32(840), float32(400)
	tt.Move(cx, cy)

	// Scroll up significantly.
	for i := 0; i < 6; i++ {
		tt.Wheel(cx, cy, 0, -120)
	}
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	upY := wbChatScroll.Y

	// 1. Toggling a banner above the chat stream must NOT reset scroll position (stable key).
	st.StatusBanner = "测试提示条"
	st.ShowManualModal = true
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-upY)) > 80 {
		t.Fatalf("banner toggle unexpectedly reset scroll position: before=%v after=%v MaxY=%v", upY, wbChatScroll.Y, wbChatScroll.MaxY)
	}
	st.StatusBanner = ""
	st.ShowManualModal = false
	tt.Frame()

	// 2. Submitting a new chat message while scrolled up jumps cleanly to bottom.
	st.FreeAskQuestion = "其他条件不变，帮我验算 (18+24)/7"
	st.submitChat(false)
	settle(st)
	tt.Frame()
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-wbChatScroll.MaxY)) > 2 {
		t.Fatalf("submitChat from scrolled-up state did not jump to bottom: Y=%v MaxY=%v", wbChatScroll.Y, wbChatScroll.MaxY)
	}

	// 3. Opening right panel narrows chat column (increasing MaxY); when pinned at bottom it stays at bottom,
	//    and mouse wheel UP over the narrowed center pane works immediately.
	beforeOpenMaxY := wbChatScroll.MaxY
	wbRightOpen, wbRightTab = true, "notes"
	tt.Frame()
	tt.Frame()
	if wbChatScroll.MaxY < beforeOpenMaxY {
		t.Fatalf("expected narrowed chat with right panel open to not shrink MaxY drastically: before=%v after=%v", beforeOpenMaxY, wbChatScroll.MaxY)
	}
	if math.Abs(float64(wbChatScroll.Y-wbChatScroll.MaxY)) > 2 {
		t.Fatalf("opening right panel while pinned lost bottom alignment: Y=%v MaxY=%v", wbChatScroll.Y, wbChatScroll.MaxY)
	}
	centerX := float32(520) // center of the 54% left split pane
	tt.Move(centerX, cy)
	splitMaxY := wbChatScroll.MaxY
	tt.Wheel(centerX, cy, 0, -120)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-(splitMaxY-120))) > 2 {
		t.Fatalf("wheel UP with right panel open failed: got Y=%v want ~%v", wbChatScroll.Y, splitMaxY-120)
	}

	// 4. Desk jumpID ScrollIntoView must not be overridden by snap-to-bottom.
	wbRightOpen = false
	tt.Frame()
	st.desk.jumpID = "study-u-2"
	tt.Frame()
	tt.Frame()
	if st.desk.jumpID != "" {
		t.Fatalf("expected desk.jumpID to be consumed, still %q", st.desk.jumpID)
	}
	if wbChatScroll.Y >= wbChatScroll.MaxY-500 {
		t.Fatalf("expected jumpID to scroll near earlier message instead of bottom: Y=%v MaxY=%v", wbChatScroll.Y, wbChatScroll.MaxY)
	}
}

func TestWorkbenchWheelOverMarkdownCodeTableAndSidebar(t *testing.T) {
	st, _ := newHeadlessState(t)
	seedLongChatConversation(t, st, 12)

	// Append a tutor message containing both a Markdown table and a fenced code block at the bottom.
	st.Messages = append(st.Messages, ChatMessage{
		Role:      "tutor",
		Timestamp: "2026-12-25 10:55:00",
		Title:     "老师",
		Body: "对比表：\n\n| 特征 | 未标准化 | 标准化后 |\n| --- | --- | --- |\n| 酒精 | 13.5 | 0.12 |\n| 脯氨酸 | 1050.0 | 1.85 |\n\n```python\ndef standardize(xs):\n    return [(x - mu) / sigma for x in xs]\n```\n",
	})

	tt := newHeadlessTester(t, st, false)
	tt.Frame()

	// 1. Wheel UP directly over the Markdown table / code block must bubble to vertical chat scroll.
	maxY := wbChatScroll.MaxY
	if maxY <= 200 {
		t.Fatalf("expected scrollable chat stream, got MaxY=%v", maxY)
	}
	targetRect, ok := tt.Find("脯氨酸")
	if !ok {
		t.Fatalf("expected markdown table text to be visible at bottom")
	}
	px, py := targetRect.X+targetRect.W/2, targetRect.Y+targetRect.H/2
	tt.Move(px, py)
	tt.Wheel(px, py, 0, -120)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(wbChatScroll.Y-(maxY-120))) > 2 {
		t.Fatalf("wheel UP over markdown table failed: got Y=%v want ~%v", wbChatScroll.Y, maxY-120)
	}

	// 2. Sidebar material tree vertical wheel scrolling when many sections exist.
	var longDoc strings.Builder
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&longDoc, "# 第%d章 机器学习主题%d\n\n这是第 %d 章的正文内容。\n\n", i, i, i)
	}
	importCourseTestMaterial(t, st, "ml_toc_scroll.md", longDoc.String())
	tt.Frame()

	firstItem, ok := tt.Find("第1章 机器学习主题1")
	if !ok {
		t.Fatalf("expected first sidebar target to be visible")
	}
	sx, sy := float32(120), float32(420)
	tt.Move(sx, sy)
	tt.Wheel(sx, sy, 0, 180)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	afterItem, ok := tt.Find("第1章 机器学习主题1")
	if !ok {
		t.Fatalf("expected first sidebar target label to remain queryable")
	}
	if afterItem.Y >= firstItem.Y-20 {
		t.Fatalf("sidebar wheel DOWN did not scroll material tree: beforeY=%v afterY=%v", firstItem.Y, afterItem.Y)
	}
}

