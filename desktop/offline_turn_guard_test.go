package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/xiaomai1011/Aporis/core/engine"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func installOfflineProbeProvider(t *testing.T, s *AppState) (*int32, *[]string, func()) {
	t.Helper()
	var calls int32
	var mu sync.Mutex
	var paths []string
	payload := []byte(`{"choices":[{"message":{"role":"assistant","content":"本地桩模型回答"},"finish_reason":"stop"}]}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
	vision := false
	client, err := llm.NewOpenAIClient(llm.Config{
		Provider:       llm.ProviderOpenAI,
		BaseURL:        srv.URL + "/v1",
		APIKey:         "sk-offline-test",
		Model:          "probe-model",
		SupportsVision: &vision,
	})
	if err != nil {
		srv.Close()
		t.Fatalf("NewOpenAIClient: %v", err)
	}
	cfg := s.buildHarnessConfig(client)
	if err := s.harness.Close(); err != nil {
		srv.Close()
		t.Fatalf("close harness: %v", err)
	}
	h, err := engine.NewHarness(cfg)
	if err != nil {
		srv.Close()
		t.Fatalf("new harness: %v", err)
	}
	s.harness = h
	s.provider = client
	atomic.StoreInt32(&calls, 0)
	return &calls, &paths, func() {
		mu.Lock()
		t.Logf("model probe requests=%d paths=%v", atomic.LoadInt32(&calls), append([]string(nil), paths...))
		mu.Unlock()
		srv.Close()
	}
}

func TestTurnRequiresOfflineBoundaries(t *testing.T) {
	blocked := []string{
		"这轮保持离线。帮我查一下 scikit-learn 最新版",
		"这次不要发出任何网络请求。帮我查一下 scikit-learn 最新版",
		"这轮保持离线。为什么 KNN 要标准化？",
		"stay offline and explain KNN",
		"请勿访问网络，帮我核实 scikit-learn 最新版本",
		"这轮保持离线，为什么算距离前要标准化？",
		"为什么 KNN 要标准化，这轮保持离线。",
		"为什么 KNN 要标准化？这轮保持离线。",
		"为什么要先划分训练集，不要调用远程模型。",
		"什么是过拟合，别联网。",
		"请不要把这段话发给远程模型，解释一下 KNN。",
		"这次不要发出任何网络请求，帮我解释为什么 PCA 只画两维",
		"请保持离线解释为什么要标准化",
	}
	for _, q := range blocked {
		if !turnRequiresOffline(q) {
			t.Errorf("应识别为整轮离线: %q", q)
		}
	}
	allowed := []string{
		"离线学习是什么？",
		"为什么不能联网搜索？",
		"你刚才说保持离线是什么意思",
		"我只想翻译这句话：“这轮保持离线”",
		"不用搜索，解释一下 KNN",
		"不要搜索，直接讲 KNN",
		"不要搜索，解释一下 KNN",
		"只用本页，解释一下这段内容",
		"只用我上传的材料，帮我解释公式",
		"帮我写一段本地运行的排序代码",
	}
	for _, q := range allowed {
		if turnRequiresOffline(q) {
			t.Errorf("不应误判为整轮离线: %q", q)
		}
	}
}

func TestOfflineTurnBlocksAllOutboundModelCallsFromSubmitChat(t *testing.T) {
	s, _ := newHeadlessState(t)
	s.LoadSampleMaterialAsync()
	settle(s)
	if !s.studying() {
		t.Fatalf("expected study state: %s", s.ErrorBanner)
	}
	calls, _, done := installOfflineProbeProvider(t, s)
	defer done()

	offline := []string{
		"这轮保持离线。帮我查一下 scikit-learn 最新版",
		"这次不要发出任何网络请求。帮我查一下 scikit-learn 最新版",
		"这轮保持离线，为什么算距离前要标准化？",
		"为什么 KNN 要标准化，这轮保持离线。",
		"为什么要先划分训练集，不要调用远程模型。",
		"什么是过拟合，别联网。",
		"请不要把这段话发给远程模型，解释一下 KNN。",
		"这次不要发出任何网络请求，帮我解释为什么 PCA 只画两维",
		"请保持离线解释为什么要标准化",
	}
	for _, q := range offline {
		atomic.StoreInt32(calls, 0)
		before := len(s.Messages)
		s.ErrorBanner = ""
		s.StatusBanner = ""
		s.FreeAskQuestion = q
		s.submitChat(false)
		settle(s)
		t.Logf("offline query=%q requests=%d draft=%q status=%q", q, atomic.LoadInt32(calls), s.FreeAskQuestion, s.StatusBanner)
		if got := atomic.LoadInt32(calls); got != 0 {
			t.Errorf("明确离线请求仍触发模型/网络调用 %q: requests=%d", q, got)
		}
		if s.FreeAskQuestion != q {
			t.Errorf("离线请求未保留草稿 %q: draft=%q", q, s.FreeAskQuestion)
		}
		if s.ErrorBanner != "" {
			t.Errorf("离线请求不应报错 %q: %q", q, s.ErrorBanner)
		}
		if len(s.Messages) <= before || !strings.Contains(lastMessage(s).Body, "离线") {
			t.Errorf("离线请求缺少可见本地说明 %q: %+v status=%q", q, lastMessage(s), s.StatusBanner)
		}
	}

	// Guard runs before navigation/practice dispatch too.
	atomic.StoreInt32(calls, 0)
	offlinePractice := "这轮保持离线。帮我出一道 KNN 题"
	s.FreeAskQuestion = offlinePractice
	s.submitChat(false)
	settle(s)
	if got := atomic.LoadInt32(calls); got != 0 {
		t.Fatalf("离线练习请求触发了模型调用: requests=%d", got)
	}
	if s.ActiveActivity != nil || s.FreeAskQuestion != offlinePractice {
		t.Fatalf("离线请求不应进入练习或清掉草稿: activity=%v draft=%q", s.ActiveActivity, s.FreeAskQuestion)
	}

	// Ordinary search-limiting and concept questions still reach the configured teacher.
	for _, q := range []string{
		"不用搜索，解释一下 KNN 为什么需要标准化",
		"只用本页，解释一下这段内容",
		"离线学习是什么？",
	} {
		atomic.StoreInt32(calls, 0)
		s.ErrorBanner = ""
		s.FreeAskQuestion = q
		s.submitChat(false)
		settle(s)
		t.Logf("allowed query=%q requests=%d draft=%q err=%q", q, atomic.LoadInt32(calls), s.FreeAskQuestion, s.ErrorBanner)
		if atomic.LoadInt32(calls) == 0 {
			t.Fatalf("普通提问不应被离线保护拦截 %q", q)
		}
		if s.ErrorBanner != "" {
			t.Fatalf("普通提问失败 %q: %q", q, s.ErrorBanner)
		}
	}
}

func TestOfflineLocalCodeAndCodeCommentsDoNotCallModel(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("The desktop worker requires a Windows job")
	}
	s, _ := newHeadlessState(t)
	s.LoadSampleMaterialAsync()
	settle(s)
	if !s.studying() {
		t.Fatalf("expected study state: %s", s.ErrorBanner)
	}
	calls, _, done := installOfflineProbeProvider(t, s)
	defer done()

	// Pure local execution under an explicit offline request, even when the
	// code comment mentions 解释, must run locally with zero model calls.
	pure := "请离线运行这段代码\n```python\n# 这里解释一下输出\nprint(2+3)\n```"
	atomic.StoreInt32(calls, 0)
	s.ErrorBanner = ""
	s.FreeAskQuestion = pure
	s.submitChat(false)
	settle(s)
	t.Logf("offline local code requests=%d draft=%q body=%q", atomic.LoadInt32(calls), s.FreeAskQuestion, lastMessage(s).Body)
	if got := atomic.LoadInt32(calls); got != 0 {
		t.Fatalf("离线纯本地执行不应调用模型: requests=%d", got)
	}
	if s.ErrorBanner != "" || !strings.Contains(lastMessage(s).Body, "\n5") {
		t.Fatalf("离线纯本地执行缺少真实输出: err=%q body=%q", s.ErrorBanner, lastMessage(s).Body)
	}
	// The recorded exchange keeps the student's exact wording, without spaces
	// inserted into run verbs.
	originalUser := false
	for i := range s.Messages {
		m := &s.Messages[i]
		if m.Role == "user" && m.Body == pure {
			originalUser = true
		}
	}
	if !originalUser {
		t.Fatalf("离线纯代码未按原话保存学生消息: %+v", s.Messages)
	}
	if s.ActiveSession == nil || s.harness == nil {
		t.Fatalf("缺少学习会话，无法核对历史原话")
	}
	events, err := s.harness.Store().ListEvents(s.ActiveSession.ID, 30)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	savedOriginal := false
	for _, ev := range events {
		if ev.EventType != memory.StudyTurnEvent {
			continue
		}
		var turn memory.StudyTurn
		if json.Unmarshal([]byte(ev.PayloadJSON), &turn) == nil && turn.Question == pure {
			savedOriginal = true
		}
	}
	if !savedOriginal {
		t.Fatalf("学习历史未保存离线纯代码原话 %q", pure)
	}

	// "离线执行" is also a positive run intent under the offline directive.
	offlineExec := "这轮保持离线。离线执行这段代码\n```python\nprint(4+5)\n```"
	atomic.StoreInt32(calls, 0)
	s.ErrorBanner = ""
	s.FreeAskQuestion = offlineExec
	s.submitChat(false)
	settle(s)
	t.Logf("offline exec requests=%d draft=%q body=%q", atomic.LoadInt32(calls), s.FreeAskQuestion, lastMessage(s).Body)
	if got := atomic.LoadInt32(calls); got != 0 {
		t.Fatalf("离线执行纯本地代码不应调用模型: requests=%d", got)
	}
	if s.ErrorBanner != "" || !strings.Contains(lastMessage(s).Body, "\n9") {
		t.Fatalf("离线执行缺少真实输出: err=%q body=%q", s.ErrorBanner, lastMessage(s).Body)
	}

	// Negated run requests must never execute locally; keep the draft and
	// show the local offline notice with zero model requests.
	for _, q := range []string{
		"这轮保持离线。不要运行这段代码\n```python\nprint(9+9)\n```",
		"这轮保持离线，别运行这段代码\n```python\nprint(9+9)\n```",
		"这轮保持离线，不要离线运行这段代码\n```python\nprint(9+9)\n```",
	} {
		atomic.StoreInt32(calls, 0)
		before := len(s.Messages)
		s.ErrorBanner = ""
		s.FreeAskQuestion = q
		s.submitChat(false)
		settle(s)
		t.Logf("offline negated code query=%q requests=%d draft=%q body=%q", q, atomic.LoadInt32(calls), s.FreeAskQuestion, lastMessage(s).Body)
		if got := atomic.LoadInt32(calls); got != 0 {
			t.Fatalf("离线否定运行请求不应调用模型: %q requests=%d", q, got)
		}
		if s.FreeAskQuestion != q || s.ErrorBanner != "" {
			t.Fatalf("离线否定运行应保留草稿且不报错: draft=%q err=%q", s.FreeAskQuestion, s.ErrorBanner)
		}
		if len(s.Messages) <= before || lastMessage(s).Role != "system" || !strings.Contains(lastMessage(s).Body, "离线") {
			t.Fatalf("离线否定运行缺少本地离线说明或疑似执行: %+v", lastMessage(s))
		}
	}

	// The local-code whitelist requires an active study target selection.
	for _, targetID := range []string{"", "missing-target"} {
		atomic.StoreInt32(calls, 0)
		savedTarget := s.SelectedTargetID
		s.SelectedTargetID = targetID
		before := len(s.Messages)
		s.ErrorBanner = ""
		s.FreeAskQuestion = pure
		s.submitChat(false)
		settle(s)
		s.SelectedTargetID = savedTarget
		t.Logf("offline code without valid target=%q requests=%d draft=%q", targetID, atomic.LoadInt32(calls), s.FreeAskQuestion)
		if got := atomic.LoadInt32(calls); got != 0 {
			t.Fatalf("无有效学习目标时离线代码不应调用模型: target=%q requests=%d", targetID, got)
		}
		if s.FreeAskQuestion != pure || s.ErrorBanner != "" {
			t.Fatalf("无有效学习目标时应保留草稿: draft=%q err=%q", s.FreeAskQuestion, s.ErrorBanner)
		}
		if len(s.Messages) <= before || lastMessage(s).Role != "system" || !strings.Contains(lastMessage(s).Body, "离线") {
			t.Fatalf("无有效学习目标时缺少离线说明: %+v", lastMessage(s))
		}
	}

	// Run-and-explain and any outbound risk keep the draft and local notice.
	for _, q := range []string{
		"请离线运行并解释这段代码\n```python\nprint(2+3)\n```",
		"请离线运行这段代码，顺便帮我查一下 scikit-learn 最新版\n```python\nprint(2+3)\n```",
	} {
		atomic.StoreInt32(calls, 0)
		before := len(s.Messages)
		s.ErrorBanner = ""
		s.FreeAskQuestion = q
		s.submitChat(false)
		settle(s)
		t.Logf("offline risky code query=%q requests=%d draft=%q", q, atomic.LoadInt32(calls), s.FreeAskQuestion)
		if got := atomic.LoadInt32(calls); got != 0 {
			t.Fatalf("离线执行并解释/外发风险不应调用模型: %q requests=%d", q, got)
		}
		if s.FreeAskQuestion != q || s.ErrorBanner != "" {
			t.Fatalf("应保留草稿且不报错: draft=%q err=%q", s.FreeAskQuestion, s.ErrorBanner)
		}
		if len(s.Messages) <= before || !strings.Contains(lastMessage(s).Body, "离线") {
			t.Fatalf("缺少本地离线说明: %q", q)
		}
	}

	// Outside an offline directive, a comment mentioning 解释 still means a
	// run-only code request and must not call the model.
	normal := "帮我运行这段代码\n```python\n# 这里解释一下输出\nprint(2+3)\n```"
	atomic.StoreInt32(calls, 0)
	s.ErrorBanner = ""
	s.FreeAskQuestion = normal
	s.submitChat(false)
	settle(s)
	t.Logf("normal run-only code requests=%d body=%q", atomic.LoadInt32(calls), lastMessage(s).Body)
	if got := atomic.LoadInt32(calls); got != 0 {
		t.Fatalf("只运行代码不应因注释含解释而调用模型: requests=%d", got)
	}
	if s.ErrorBanner != "" || !strings.Contains(lastMessage(s).Body, "\n5") {
		t.Fatalf("只运行代码缺少真实输出: err=%q body=%q", s.ErrorBanner, lastMessage(s).Body)
	}
}
