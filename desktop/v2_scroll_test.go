package main

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/xiaomai1011/Aporis/core/memory"
)

func seedV2LongConversation(t *testing.T, st *AppState, turns int) {
	t.Helper()
	sess, err := st.harness.CreateV2Session("滚轮平滑测试", "", "")
	if err != nil {
		t.Fatalf("CreateV2Session: %v", err)
	}
	for i := 1; i <= turns; i++ {
		_, err := st.harness.Store().AppendSessionMessage(memory.SessionMessage{
			SessionID: sess.ID,
			Role:      "user",
			Content:   fmt.Sprintf("第 %d 轮提问：请详细解释主成分分析的第 %d 个性质。", i, i),
		})
		if err != nil {
			t.Fatal(err)
		}
		body := strings.Repeat(fmt.Sprintf("这是第 %d 轮结构化精讲内容，用于验证 MyGo 原生滚动容器的鼠标滚轮上下流畅性。\n\n", i), 4)
		_, err = st.harness.Store().AppendSessionMessage(memory.SessionMessage{
			SessionID: sess.ID,
			Role:      "assistant",
			Content:   body,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	st.RefreshAll()
	st.SelectSession(sess.ID)
	st.RightOpen = false
}

func TestV2DeskChatWheelScrollUpDownAndNoIdleSnapBack(t *testing.T) {
	st, _ := newV2TestState(t, nil)
	seedV2LongConversation(t, st, 14)

	tt := ui.NewTesterWith(st.view, testWinW, testWinH, ui.TesterOptions{Dark: false})
	tt.Frame()
	if deskChatScroll.MaxY <= 200 {
		t.Fatalf("expected scrollable chat stream (MaxY > 200), got MaxY=%v", deskChatScroll.MaxY)
	}
	maxY := deskChatScroll.MaxY
	if math.Abs(float64(deskChatScroll.Y-maxY)) > 2 {
		t.Fatalf("expected initial chat stream pinned at bottom: Y=%v MaxY=%v", deskChatScroll.Y, maxY)
	}

	cx, cy := float32(820), float32(420)
	tt.Move(cx, cy)

	// 1. Wheel UP from bottom must glide upward smoothly.
	tt.Wheel(cx, cy, 0, -120)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(deskChatScroll.Y-(maxY-120))) > 3 {
		t.Fatalf("wheel UP failed: got Y=%v want ~%v", deskChatScroll.Y, maxY-120)
	}

	// 2. Idle frames must NOT snap back to bottom.
	tt.Frame()
	tt.Frame()
	if math.Abs(float64(deskChatScroll.Y-(maxY-120))) > 3 {
		t.Fatalf("idle frames snapped scroll back: got Y=%v want ~%v", deskChatScroll.Y, maxY-120)
	}

	// 3. Scroll up further; incoming streaming text must NOT yank user back to bottom.
	for i := 0; i < 4; i++ {
		tt.Wheel(cx, cy, 0, -120)
	}
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	readingY := deskChatScroll.Y

	st.Busy = true
	st.StreamingText = strings.Repeat("正在流式输出的新段落，用户此时正向上浏览历史消息。\n\n", 8)
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(deskChatScroll.Y-readingY)) > 3 {
		t.Fatalf("streaming yanked scrolled-up user: got Y=%v want ~%v", deskChatScroll.Y, readingY)
	}

	// 4. Scroll back down to exact bottom; immediate wheel UP must work again.
	st.Busy = false
	st.StreamingText = ""
	for i := 0; i < 12; i++ {
		tt.Wheel(cx, cy, 0, 120)
	}
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(deskChatScroll.Y-deskChatScroll.MaxY)) > 2 {
		t.Fatalf("expected return to bottom: Y=%v MaxY=%v", deskChatScroll.Y, deskChatScroll.MaxY)
	}
	bottomY := deskChatScroll.MaxY
	tt.Wheel(cx, cy, 0, -150)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if math.Abs(float64(deskChatScroll.Y-(bottomY-150))) > 3 {
		t.Fatalf("wheel UP after reaching bottom failed: got Y=%v want ~%v", deskChatScroll.Y, bottomY-150)
	}
}
