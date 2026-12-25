package knowledge

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/ingest"
	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

func boolPtr(b bool) *bool { return &b }

func TestFormatChunkLocator(t *testing.T) {
	cases := []struct {
		name string
		ch   memory.Chunk
		want string
	}{
		{"page", memory.Chunk{PageNo: 3, StartLine: 1, EndLine: 2, Heading: "h"}, "第 3 页"},
		{"line range", memory.Chunk{StartLine: 5, EndLine: 9}, "L5-L9"},
		{"single line equal", memory.Chunk{StartLine: 5, EndLine: 5}, "L5"},
		{"single line missing end", memory.Chunk{StartLine: 5}, "L5"},
		{"heading fallback", memory.Chunk{Heading: "章节标题"}, "章节标题"},
	}
	for _, tc := range cases {
		if got := FormatChunkLocator(tc.ch); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestExtractAndSaveMarkdownEndToEnd(t *testing.T) {
	md := "# 计算机网络\n\n## TCP 三次握手\n\n客户端发送 SYN，服务端回复 SYN-ACK，客户端再发送 ACK，连接建立。\n\n## 拥塞控制\n\n慢启动阶段拥塞窗口指数增长。\n"
	ingRes, err := ingest.IngestBytes("tcp.md", []byte(md), ingest.Options{})
	if err != nil {
		t.Fatalf("IngestBytes: %v", err)
	}
	reply := `{
  "subject": "计算机网络",
  "knowledge_points": [{
    "title": "TCP 三次握手",
    "summary": "通过 SYN、SYN-ACK、ACK 建立可靠连接",
    "chunk_seq": 2,
    "source_locator": "",
    "rubric": [
      {"criterion": "能说出三次握手的报文顺序", "weight": 2.0, "must_hit": true},
      {"criterion": "能解释第三次 ACK 的作用", "weight": 1.0, "must_hit": false}
    ]
  }],
  "quickref_cards": [{
    "title": "三次握手速查",
    "kp_title": "TCP 三次握手",
    "summary": "客户端 SYN → 服务端 SYN-ACK → 客户端 ACK",
    "pitfalls": "忽略第三次 ACK",
    "comparisons": "与四次挥手对比",
    "locator": ""
  }]
}`
	mock := &llm.MockProvider{
		Caps:    llm.Capabilities{JSONMode: true, Streaming: true},
		Replies: []llm.MockReply{{Content: reply}},
	}
	store, err := memory.Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	res, err := NewExtractor(mock).ExtractAndSave(context.Background(), store, ingRes, ExtractOptions{})
	if err != nil {
		t.Fatalf("ExtractAndSave: %v", err)
	}

	calls := mock.Calls()
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	req := calls[0]
	if req.ResponseFormat == nil || req.ResponseFormat.Type != "json_object" {
		t.Fatalf("response format = %+v", req.ResponseFormat)
	}
	if req.Temperature == nil || *req.Temperature != 0.2 {
		t.Fatalf("temperature = %v", req.Temperature)
	}
	if len(req.Messages) != 2 || req.Messages[0].Role != llm.RoleSystem || req.Messages[1].Role != llm.RoleUser {
		t.Fatalf("messages = %+v", req.Messages)
	}
	userText := req.Messages[1].TextContent()
	if !strings.Contains(userText, "[seq=1 | ") || !strings.Contains(userText, "TCP 三次握手") {
		t.Fatalf("user prompt missing chunk header: %s", userText)
	}

	if res.Subject != "计算机网络" {
		t.Fatalf("subject = %q", res.Subject)
	}
	if res.Source.ID == "" || res.Source.Subject != "计算机网络" {
		t.Fatalf("source = %+v", res.Source)
	}
	storedSrc, err := store.GetSource(res.Source.ID)
	if err != nil || storedSrc.Subject != "计算机网络" {
		t.Fatalf("stored source = %+v, err=%v", storedSrc, err)
	}

	savedChunks, err := store.ListChunks(res.Source.ID)
	if err != nil {
		t.Fatalf("ListChunks: %v", err)
	}
	if len(savedChunks) != 3 {
		t.Fatalf("chunks = %d, want 3", len(savedChunks))
	}
	var chunk1 memory.Chunk
	for _, ch := range savedChunks {
		if ch.Seq == 2 {
			chunk1 = ch
		}
	}
	if chunk1.ID == "" {
		t.Fatal("missing persisted chunk seq=2")
	}
	wantLocator := FormatChunkLocator(chunk1)

	if len(res.Points) != 1 {
		t.Fatalf("points = %d, want 1", len(res.Points))
	}
	ep := res.Points[0]
	kp := ep.Point
	if kp.ID == "" || kp.SourceID != res.Source.ID || kp.ChunkID != chunk1.ID {
		t.Fatalf("kp binding wrong: %+v", kp)
	}
	if kp.Subject != "计算机网络" || kp.SourceLocator != wantLocator {
		t.Fatalf("kp subject/locator wrong: %+v, want locator %q", kp, wantLocator)
	}
	if kp.Status != memory.StatusUntested || !kp.Enabled {
		t.Fatalf("kp status/enabled wrong: %+v", kp)
	}
	storedKP, err := store.GetKnowledgePoint(kp.ID)
	if err != nil || storedKP.Title != "TCP 三次握手" || storedKP.SourceID != res.Source.ID {
		t.Fatalf("stored kp = %+v, err=%v", storedKP, err)
	}
	kps, err := store.ListKnowledgePoints(memory.KPFilter{SourceID: res.Source.ID})
	if err != nil || len(kps) != 1 {
		t.Fatalf("ListKnowledgePoints = %+v, err=%v", kps, err)
	}

	if len(ep.Rubrics) != 2 {
		t.Fatalf("rubrics = %d, want 2", len(ep.Rubrics))
	}
	for i, it := range ep.Rubrics {
		if it.ID == "" || it.KPID != kp.ID || it.Seq != i+1 {
			t.Fatalf("rubric %d not backfilled: %+v", i, it)
		}
	}
	if ep.Rubrics[0].Weight != 2.0 || !ep.Rubrics[0].MustHit || ep.Rubrics[1].Weight != 1.0 || ep.Rubrics[1].MustHit {
		t.Fatalf("rubric content changed: %+v", ep.Rubrics)
	}
	storedRubrics, err := store.ListRubricItems(kp.ID)
	if err != nil || len(storedRubrics) != 2 {
		t.Fatalf("ListRubricItems = %+v, err=%v", storedRubrics, err)
	}

	if len(res.QuickRefCards) != 1 {
		t.Fatalf("quickref cards = %d, want 1", len(res.QuickRefCards))
	}
	card := res.QuickRefCards[0]
	if card.ID == "" || card.SourceID != res.Source.ID || card.Subject != "计算机网络" || card.KPID != kp.ID {
		t.Fatalf("card binding wrong: %+v", card)
	}
	if len(card.Citations) == 0 {
		t.Fatal("card missing citations")
	}
	cit := card.Citations[0]
	if cit.SourceID != res.Source.ID || cit.Label != ingRes.Source.Title || cit.Locator != kp.SourceLocator {
		t.Fatalf("citation wrong: %+v", cit)
	}
	storedCard, err := store.GetQuickRefCard(card.ID)
	if err != nil || storedCard.Title != "三次握手速查" {
		t.Fatalf("stored card = %+v, err=%v", storedCard, err)
	}
	found, err := store.SearchQuickRef("三次握手", "计算机网络", "", 10)
	if err != nil || len(found) == 0 || found[0].ID != card.ID {
		t.Fatalf("SearchQuickRef = %+v, err=%v", found, err)
	}
}

func TestExtractCodeFenceAndSubjectPriority(t *testing.T) {
	ingRes, err := ingest.IngestBytes("os.md", []byte("# 操作系统\n\n死锁需要四个必要条件。\n"), ingest.Options{})
	if err != nil {
		t.Fatal(err)
	}
	reply := "以下是抽取结果：\n```json\n" +
		`{"subject":"操作系统","knowledge_points":[{"title":"死锁","summary":"四个必要条件","chunk_seq":1,"rubric":[{"criterion":"能列出四个必要条件","weight":1,"must_hit":false},{"criterion":"能说明预防方法","weight":1,"must_hit":true}]}]}` +
		"\n```\n希望对你有帮助。"
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: reply}}}
	res, err := NewExtractor(mock).Extract(context.Background(), ingRes, ExtractOptions{})
	if err != nil {
		t.Fatalf("Extract fenced json: %v", err)
	}
	if res.Subject != "操作系统" || len(res.Points) != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if !strings.Contains(res.RawResponse, "```json") {
		t.Fatalf("raw response not preserved: %q", res.RawResponse)
	}
	if res.Points[0].Rubrics[0].MustHit || !res.Points[0].Rubrics[1].MustHit {
		t.Fatalf("must_hit changed unexpectedly: %+v", res.Points[0].Rubrics)
	}
	if len(res.QuickRefCards) != 1 || res.QuickRefCards[0].Title != "死锁" {
		t.Fatalf("fallback quickref cards = %+v", res.QuickRefCards)
	}
	if len(res.QuickRefCards[0].Citations) != 1 || res.QuickRefCards[0].Citations[0].Locator == "" {
		t.Fatalf("fallback citation = %+v", res.QuickRefCards[0].Citations)
	}
	foundWarning := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "速查卡") {
			foundWarning = true
		}
	}
	if !foundWarning {
		t.Fatalf("missing fallback quickref warning: %v", res.Warnings)
	}

	// SubjectHint 优先级高于模型归类。
	mock2 := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: `{"subject":"操作系统","knowledge_points":[{"title":"死锁","summary":"x","chunk_seq":1,"rubric":[{"criterion":"a","weight":1,"must_hit":true},{"criterion":"b","weight":1,"must_hit":false}]}]}`}}}
	res2, err := NewExtractor(mock2).Extract(context.Background(), ingRes, ExtractOptions{SubjectHint: "计算机基础", GenerateQuickRef: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Subject != "计算机基础" || res2.Points[0].Point.Subject != "计算机基础" {
		t.Fatalf("subject hint not applied: %q / %+v", res2.Subject, res2.Points[0].Point)
	}

	// 模型未给学科时回退到 Source.Subject。
	ingMath, err := ingest.IngestBytes("math.md", []byte("# 极限\n\n极限定义。\n"), ingest.Options{Subject: "数学"})
	if err != nil {
		t.Fatal(err)
	}
	mock3 := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: `{"knowledge_points":[{"title":"极限","summary":"x","chunk_seq":1,"rubric":[{"criterion":"a","weight":1,"must_hit":true},{"criterion":"b","weight":1,"must_hit":false}]}]}`}}}
	res3, err := NewExtractor(mock3).Extract(context.Background(), ingMath, ExtractOptions{GenerateQuickRef: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if res3.Subject != "数学" {
		t.Fatalf("source subject fallback = %q", res3.Subject)
	}
}

func TestExtractRubricBoundaries(t *testing.T) {
	ingRes, err := ingest.IngestBytes("t.md", []byte("# 章节\n\n内容。\n"), ingest.Options{})
	if err != nil {
		t.Fatal(err)
	}
	reply := `{
  "subject": "测试学科",
  "knowledge_points": [
    {
      "title": "知识点一",
      "summary": "摘要一",
      "chunk_seq": 1,
      "rubric": [{"criterion": "唯一要点", "weight": 0, "must_hit": false}]
    },
    {
      "title": "知识点二",
      "summary": "摘要二",
      "chunk_seq": 1,
      "rubric": [
        {"criterion": " ", "weight": 1, "must_hit": true},
        {"criterion": "要点1", "weight": 0, "must_hit": false},
        {"criterion": "要点2", "weight": 0, "must_hit": false},
        {"criterion": "要点3", "weight": 0, "must_hit": false},
        {"criterion": "要点4", "weight": 0, "must_hit": false},
        {"criterion": "要点5", "weight": 0, "must_hit": false},
        {"criterion": "要点6", "weight": 0, "must_hit": false}
      ]
    }
  ],
  "quickref_cards": []
}`
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: reply}}}
	res, err := NewExtractor(mock).Extract(context.Background(), ingRes, ExtractOptions{GenerateQuickRef: boolPtr(false)})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(res.Points) != 2 {
		t.Fatalf("points = %d, want 2", len(res.Points))
	}

	p0 := res.Points[0]
	if len(p0.Rubrics) != 2 {
		t.Fatalf("p0 rubrics = %d, want 2: %+v", len(p0.Rubrics), p0.Rubrics)
	}
	if p0.Rubrics[0].Criterion != "唯一要点" || p0.Rubrics[0].Weight != 1.0 || !p0.Rubrics[0].MustHit {
		t.Fatalf("p0 rubric[0] = %+v", p0.Rubrics[0])
	}
	if p0.Rubrics[1].Criterion == "" || p0.Rubrics[1].Weight != 1.0 || p0.Rubrics[1].MustHit {
		t.Fatalf("p0 padded rubric[1] = %+v", p0.Rubrics[1])
	}
	if p0.Rubrics[0].Seq != 1 || p0.Rubrics[1].Seq != 2 {
		t.Fatalf("p0 rubric seq wrong: %+v", p0.Rubrics)
	}

	p1 := res.Points[1]
	if len(p1.Rubrics) != 4 {
		t.Fatalf("p1 rubrics = %d, want 4: %+v", len(p1.Rubrics), p1.Rubrics)
	}
	for i, want := range []string{"要点1", "要点2", "要点3", "要点4"} {
		if p1.Rubrics[i].Criterion != want {
			t.Fatalf("p1 rubric[%d] = %q, want %q", i, p1.Rubrics[i].Criterion, want)
		}
		if p1.Rubrics[i].Weight != 1.0 {
			t.Fatalf("p1 rubric[%d] weight = %v", i, p1.Rubrics[i].Weight)
		}
		if (i == 0) != p1.Rubrics[i].MustHit {
			t.Fatalf("p1 rubric[%d] must_hit = %v", i, p1.Rubrics[i].MustHit)
		}
	}

	padWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "知识点一") && strings.Contains(w, "兜底") {
			padWarn = true
		}
	}
	if !padWarn {
		t.Fatalf("missing rubric padding warning: %v", res.Warnings)
	}
}

func makeTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png encode: %v", err)
	}
	return buf.Bytes()
}

func TestExtractMultimodalImage(t *testing.T) {
	pngData := makeTestPNG(t)
	ingRes, err := ingest.IngestBytes("shot.png", pngData, ingest.Options{})
	if err != nil {
		t.Fatalf("IngestBytes png: %v", err)
	}
	if ingRes.Image == nil {
		t.Fatal("expected image asset")
	}
	reply := `{
  "subject": "数学",
  "knowledge_points": [{
    "title": "图像公式",
    "summary": "从图片识别出的公式",
    "chunk_seq": 0,
    "source_locator": "",
    "rubric": [
      {"criterion": "能写出公式", "weight": 1, "must_hit": true},
      {"criterion": "能说明含义", "weight": 1, "must_hit": false}
    ]
  }],
  "quickref_cards": [{
    "title": "公式速查",
    "kp_title": "图像公式",
    "summary": "公式要点",
    "pitfalls": "",
    "comparisons": "",
    "locator": ""
  }]
}`
	mock := &llm.MockProvider{Caps: llm.Capabilities{Vision: true, JSONMode: true}, Replies: []llm.MockReply{{Content: reply}}}
	res, err := NewExtractor(mock).Extract(context.Background(), ingRes, ExtractOptions{})
	if err != nil {
		t.Fatalf("Extract image: %v", err)
	}
	calls := mock.Calls()
	if len(calls) != 1 || !calls[0].HasImages() {
		t.Fatalf("expected one multimodal call, got %d", len(calls))
	}
	foundImage := false
	foundImageText := false
	for _, m := range calls[0].Messages {
		for _, p := range m.Parts {
			if p.Type == llm.PartImage {
				if p.ImageMIME != "image/png" || !bytes.Equal(p.ImageData, pngData) {
					t.Fatalf("image part mismatch: mime=%q len=%d", p.ImageMIME, len(p.ImageData))
				}
				foundImage = true
			}
			if p.Type == llm.PartText && strings.Contains(p.Text, "图片素材") {
				foundImageText = true
			}
		}
	}
	if !foundImage || !foundImageText {
		t.Fatalf("image part=%v image text=%v", foundImage, foundImageText)
	}
	if len(res.Points) != 1 {
		t.Fatalf("points = %d, want 1", len(res.Points))
	}
	kp := res.Points[0].Point
	if kp.SourceLocator != "图片素材" || kp.ChunkID != "" {
		t.Fatalf("image kp locator/chunk = %+v", kp)
	}
	if kp.Status != memory.StatusUntested || !kp.Enabled {
		t.Fatalf("image kp status = %+v", kp)
	}
	if len(res.QuickRefCards) != 1 || res.QuickRefCards[0].Citations[0].Locator != "图片素材" {
		t.Fatalf("image quickref = %+v", res.QuickRefCards)
	}

	mockNoVision := &llm.MockProvider{Caps: llm.Capabilities{Vision: false}, Replies: []llm.MockReply{{Content: reply}}}
	_, err = NewExtractor(mockNoVision).Extract(context.Background(), ingRes, ExtractOptions{})
	if !errors.Is(err, llm.ErrVisionNotSupported) {
		t.Fatalf("err = %v, want ErrVisionNotSupported", err)
	}
	if len(mockNoVision.Calls()) != 0 {
		t.Fatalf("vision-less provider should not be called, calls=%d", len(mockNoVision.Calls()))
	}
}

func TestExtractInvalidJSONAndEmptyPoints(t *testing.T) {
	ingRes, err := ingest.IngestBytes("t.md", []byte("# 章节\n\n内容。\n"), ingest.Options{})
	if err != nil {
		t.Fatal(err)
	}
	badReplies := []string{
		"这不是 JSON",
		"```json\n{broken\n```",
		`{"subject":"数学","knowledge_points":[]}`,
		`{}`,
	}
	for i, reply := range badReplies {
		mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: reply}}}
		_, err := NewExtractor(mock).Extract(context.Background(), ingRes, ExtractOptions{GenerateQuickRef: boolPtr(false)})
		if err == nil {
			t.Fatalf("case %d: expected error", i)
		}
		if i >= 2 && !strings.Contains(err.Error(), "考点") {
			t.Fatalf("case %d: unclear error: %v", i, err)
		}
	}

	if _, err := NewExtractor(nil).Extract(context.Background(), ingRes, ExtractOptions{}); err == nil {
		t.Fatal("expected nil provider error")
	}
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}}
	if _, err := NewExtractor(mock).Extract(context.Background(), nil, ExtractOptions{}); err == nil {
		t.Fatal("expected nil input error")
	}
	if _, err := NewExtractor(mock).Extract(context.Background(), &ingest.Result{}, ExtractOptions{}); err == nil {
		t.Fatal("expected empty input error")
	}
	if _, err := NewExtractor(mock).ExtractAndSave(context.Background(), nil, ingRes, ExtractOptions{}); err == nil {
		t.Fatal("expected nil store error")
	}
}

func TestExtractPromptTruncationAndMaxPoints(t *testing.T) {
	long := "# 长资料\n\n" + strings.Repeat("中文内容", 400) + "\n"
	ingRes, err := ingest.IngestBytes("long.md", []byte(long), ingest.Options{MaxChunkBytes: 100000})
	if err != nil {
		t.Fatal(err)
	}
	reply := `{
  "subject": "语文",
  "knowledge_points": [
    {"title":"考点1","summary":"s1","chunk_seq":1,"rubric":[{"criterion":"a","weight":1,"must_hit":true},{"criterion":"b","weight":1,"must_hit":false}]},
    {"title":"考点2","summary":"s2","chunk_seq":1,"rubric":[{"criterion":"a","weight":1,"must_hit":true},{"criterion":"b","weight":1,"must_hit":false}]},
    {"title":"考点3","summary":"s3","chunk_seq":1,"rubric":[{"criterion":"a","weight":1,"must_hit":true},{"criterion":"b","weight":1,"must_hit":false}]}
  ]
}`
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: reply}}}
	res, err := NewExtractor(mock).Extract(context.Background(), ingRes, ExtractOptions{
		MaxPoints:        2,
		MaxPromptBytes:   120,
		GenerateQuickRef: boolPtr(false),
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if len(res.Points) != 2 {
		t.Fatalf("points = %d, want 2", len(res.Points))
	}
	truncWarn, maxWarn := false, false
	for _, w := range res.Warnings {
		if strings.Contains(w, "截断") && strings.Contains(w, "120") {
			truncWarn = true
		}
		if strings.Contains(w, "超过上限") {
			maxWarn = true
		}
	}
	if !truncWarn || !maxWarn {
		t.Fatalf("warnings = %v", res.Warnings)
	}
	userText := mock.Calls()[0].Messages[1].TextContent()
	if !utf8.ValidString(userText) {
		t.Fatal("truncated prompt is not valid UTF-8")
	}
	if strings.Count(userText, "中文内容") >= 40 {
		t.Fatalf("prompt not truncated enough: %d occurrences", strings.Count(userText, "中文内容"))
	}
	if len(res.QuickRefCards) != 0 {
		t.Fatalf("GenerateQuickRef=false still produced cards: %+v", res.QuickRefCards)
	}
}

type knowledgeStubSearcher struct {
	results []grounding.SearchResult
	calls   int
	queries []string
}

func (s *knowledgeStubSearcher) Name() string { return "stub" }

func (s *knowledgeStubSearcher) Search(ctx context.Context, query string, maxResults int) ([]grounding.SearchResult, error) {
	s.calls++
	s.queries = append(s.queries, query)
	return s.results, nil
}

func newKnowledgeStubGrounder(searcher *knowledgeStubSearcher) *grounding.Grounder {
	return grounding.NewGrounder(grounding.Config{Enabled: true, Provider: "stub", MaxResults: 3}, searcher)
}

const quickRefGroundingReply = `{
  "subject": "计算机网络",
  "knowledge_points": [{
    "title": "TCP 三次握手",
    "summary": "SYN、SYN-ACK、ACK",
    "chunk_seq": 1,
    "rubric": [
      {"criterion": "能说出三次握手报文", "weight": 1, "must_hit": true},
      {"criterion": "能说明同步序列号", "weight": 1, "must_hit": false}
    ]
  }],
  "quickref_cards": [{
    "title": "三次握手速查",
    "kp_title": "TCP 三次握手",
    "summary": "SYN → SYN-ACK → ACK",
    "pitfalls": "漏掉第三次 ACK",
    "comparisons": "与四次挥手对比",
    "locator": "L1"
  }]
}`

func TestQuickRefGroundingAutoShortImageAndLong(t *testing.T) {
	searcher := &knowledgeStubSearcher{results: []grounding.SearchResult{
		{Title: "TCP 握手参考", URL: "https://example.com/tcp", Snippet: "三次握手", Source: "stub"},
	}}
	grounder := newKnowledgeStubGrounder(searcher)

	// 默认普通导入：短提纲在 auto/默认模式下不自动外搜。
	short, err := ingest.IngestBytes("short.md", []byte("# 提纲\n\nTCP 三次握手建立连接。\n"), ingest.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"", "auto"} {
		searcher.calls = 0
		mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: quickRefGroundingReply}}}
		res, err := NewExtractor(mock).Extract(context.Background(), short, ExtractOptions{
			Grounder: grounder, WebGroundingMode: mode,
		})
		if err != nil {
			t.Fatalf("Extract short mode=%q: %v", mode, err)
		}
		if searcher.calls != 0 {
			t.Fatalf("短提纲 mode=%q 不应自动联网，实际调用 %d 次", mode, searcher.calls)
		}
		if len(res.QuickRefCards) != 1 || len(res.QuickRefCards[0].Citations) != 1 {
			t.Fatalf("短提纲 mode=%q 应只保留本地引用: %+v", mode, res.QuickRefCards)
		}
		cits := res.QuickRefCards[0].Citations
		if cits[0].URL != "" || cits[0].SourceID != short.Source.ID {
			t.Fatalf("本地引用异常: %+v", cits[0])
		}
	}

	// off 模式不联网
	searcher.calls = 0
	mock2 := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: quickRefGroundingReply}}}
	resOff, err := NewExtractor(mock2).Extract(context.Background(), short, ExtractOptions{
		Grounder: grounder, WebGroundingMode: "off",
	})
	if err != nil {
		t.Fatalf("Extract off: %v", err)
	}
	if searcher.calls != 0 || len(resOff.QuickRefCards[0].Citations) != 1 {
		t.Fatalf("off 模式不应联网: calls=%d cits=%+v", searcher.calls, resOff.QuickRefCards[0].Citations)
	}

	// 图片素材在默认/auto 下也不自动外搜
	pngData := makeTestPNG(t)
	imgRes, err := ingest.IngestBytes("shot.png", pngData, ingest.Options{})
	if err != nil {
		t.Fatal(err)
	}
	searcher.calls = 0
	mockImg := &llm.MockProvider{Caps: llm.Capabilities{Vision: true, JSONMode: true}, Replies: []llm.MockReply{{Content: quickRefGroundingReply}}}
	resImg, err := NewExtractor(mockImg).Extract(context.Background(), imgRes, ExtractOptions{
		Grounder: grounder, WebGroundingMode: "auto",
	})
	if err != nil {
		t.Fatalf("Extract image: %v", err)
	}
	if searcher.calls != 0 || len(resImg.QuickRefCards[0].Citations) != 1 {
		t.Fatalf("图片素材默认不应联网: calls=%d cits=%+v", searcher.calls, resImg.QuickRefCards[0].Citations)
	}

	// 长文 (>=600 rune) 在 auto 下不联网
	longText := "# 长文\n\n" + strings.Repeat("中文内容", 200) + "\n"
	longRes, err := ingest.IngestBytes("long.md", []byte(longText), ingest.Options{MaxChunkBytes: 100000})
	if err != nil {
		t.Fatal(err)
	}
	searcher.calls = 0
	mockLong := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: quickRefGroundingReply}}}
	resLong, err := NewExtractor(mockLong).Extract(context.Background(), longRes, ExtractOptions{
		Grounder: grounder, WebGroundingMode: "auto",
	})
	if err != nil {
		t.Fatalf("Extract long: %v", err)
	}
	if searcher.calls != 0 || len(resLong.QuickRefCards[0].Citations) != 1 {
		t.Fatalf("长文 auto 不应联网: calls=%d cits=%+v", searcher.calls, resLong.QuickRefCards[0].Citations)
	}

	// always 模式下长文也联网
	searcher.calls = 0
	mockAlways := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: quickRefGroundingReply}}}
	resAlways, err := NewExtractor(mockAlways).Extract(context.Background(), longRes, ExtractOptions{
		Grounder: grounder, WebGroundingMode: "always",
	})
	if err != nil || searcher.calls != 1 || len(resAlways.QuickRefCards[0].Citations) != 2 {
		t.Fatalf("always 模式应联网: calls=%d err=%v", searcher.calls, err)
	}
}

func TestQuickRefGroundingExtractAndSavePreservesURL(t *testing.T) {
	searcher := &knowledgeStubSearcher{results: []grounding.SearchResult{
		{Title: "TCP 握手参考", URL: "https://example.com/tcp", Snippet: "三次握手", Source: "stub"},
	}}
	grounder := newKnowledgeStubGrounder(searcher)
	short, err := ingest.IngestBytes("short.md", []byte("# 提纲\n\nTCP 三次握手建立连接。\n"), ingest.Options{})
	if err != nil {
		t.Fatal(err)
	}
	mock := &llm.MockProvider{Caps: llm.Capabilities{JSONMode: true}, Replies: []llm.MockReply{{Content: quickRefGroundingReply}}}
	store, err := memory.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	res, err := NewExtractor(mock).ExtractAndSave(context.Background(), store, short, ExtractOptions{
		Grounder: grounder, WebGroundingMode: "always",
	})
	if err != nil {
		t.Fatalf("ExtractAndSave: %v", err)
	}
	if len(res.QuickRefCards) != 1 {
		t.Fatalf("cards = %d", len(res.QuickRefCards))
	}
	card := res.QuickRefCards[0]
	var localCit, webCit *memory.Citation
	for i := range card.Citations {
		c := card.Citations[i]
		if c.URL != "" {
			webCit = &card.Citations[i]
		} else {
			localCit = &card.Citations[i]
		}
	}
	if localCit == nil || localCit.SourceID != res.Source.ID {
		t.Fatalf("本地引用 SourceID 未正确回填: %+v", card.Citations)
	}
	if webCit == nil || webCit.URL != "https://example.com/tcp" || webCit.SourceID != "" {
		t.Fatalf("网页引用被错误覆盖或丢失: %+v", card.Citations)
	}
	stored, err := store.GetQuickRefCard(card.ID)
	if err != nil {
		t.Fatalf("GetQuickRefCard: %v", err)
	}
	foundURL := false
	for _, c := range stored.Citations {
		if c.URL == "https://example.com/tcp" && c.SourceID == "" && c.Locator == "联网参考" {
			foundURL = true
		}
	}
	if !foundURL {
		t.Fatalf("落库后网页引用 URL 丢失: %+v", stored.Citations)
	}
}

func TestFailedModelImportLeavesNoEmptyCourse(t *testing.T) {
	in, err := ingest.IngestBytes("course.md", []byte("# 讲义\n\n按距离排序。"), ingest.Options{})
	if err != nil {
		t.Fatal(err)
	}
	st := openTargetTestStore(t)
	model := &llm.MockProvider{Replies: []llm.MockReply{{Content: "{"}}}
	if _, err := NewExtractor(model).ExtractAndSave(context.Background(), st, in, ExtractOptions{}); err == nil {
		t.Fatal("invalid response accepted")
	}
	if sources, err := st.ListSources(""); err != nil || len(sources) != 0 {
		t.Fatal(sources, err)
	}
}

func TestPDFExtractionIncludesLaterTopicsWithinDefaultBudget(t *testing.T) {
	in := &ingest.Result{
		Source: memory.Source{Title: "课程", SourceType: ingest.TypePDF},
		Chunks: []memory.Chunk{
			{Seq: 1, PageNo: 1, Content: strings.Repeat("样本", 3000)},
			{Seq: 2, PageNo: 49, Content: "末章的全新概念"},
		},
	}
	for _, limit := range []int{0, 1000} {
		model := &llm.MockProvider{Replies: []llm.MockReply{{Content: `{"knowledge_points":[{"title":"样本","chunk_seq":1}]}`}}}
		_, err := NewExtractor(model).ExtractAndSave(context.Background(), openTargetTestStore(t), in, ExtractOptions{MaxPromptBytes: limit})
		if err != nil {
			t.Fatal(err)
		}
		text := model.Calls()[0].Messages[1].Content
		if strings.Contains(text, "末章的全新概念") != (limit == 0) {
			t.Fatalf("unexpected coverage under limit %d", limit)
		}
	}
}
