package pedagogy

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/xiaomai1011/Aporis/core/llm"
)

func TestStudyNoteKeepsSpeakersSeparate(t *testing.T) {
	q := "我只数前三个。下次再讲距离。"
	reply, n := splitStudyNote(`{"reply":"取四个是三绿一红。","attempt":"三绿一红","later":"下次再讲距离。","explanation":"我只数前三个。"}`, q)
	if reply != "取四个是三绿一红。" || n.Attempt != "" || n.Explanation != "" || n.Later != "下次再讲距离。" {
		t.Fatalf("wrong attribution: %q %+v", reply, n)
	}
	reply, n = splitStudyNote(`{"reply":"老师重算。","attempt":"只数前三个","later":"不懂投票","explanation":"老师重算。"}`, "我只数前三个。")
	if n.Attempt != "只数前三个" || n.Later != "" || n.Explanation != reply {
		t.Fatalf("unverified excerpt %+v", n)
	}
	if text, _ := splitStudyNote("纯文本的讲解", q); text != "纯文本的讲解" {
		t.Fatal("unexpected format dropped a reply")
	}
	if text, _ := splitStudyNote(`{"reply":"broken`, q); text != "" {
		t.Fatal("leaked incomplete response")
	}
}

func TestStudyExplicitLater(t *testing.T) {
	for _, s := range []string{"老师，这个先留到下次。", "明天有考试，这道题下次再讲。"} {
		_, note := splitStudyNote("可以", s)
		if note.Later == "" {
			t.Fatalf("missed %s", s)
		}
	}
	for _, s := range []string{"我不想留到下次。", "不要留到下次。", "不用留到下次。", "能直接讲吗？", "上次留下的问题是「这个先留到下次」。这次请接着讲。"} {
		_, note := splitStudyNote("可以", s)
		if note.Later != "" {
			t.Fatalf("unexpected reminder for %s", s)
		}
	}
	// A genuine question may contain "不用" without negating the reminder.
	if _, note := splitStudyNote("可以", "为什么不用标准化，留到下次。"); !strings.Contains(note.Later, "标准化") {
		t.Fatalf("lost real question: %+v", note)
	}
	// The model cannot invent a reminder that the learner did not ask to keep,
	// nor override an explicit negation with a quoted fragment.
	if _, note := splitStudyNote(`{"reply":"可以","later":"不要留到下次"}`, "不要留到下次"); note.Later != "" {
		t.Fatalf("model kept a negated reminder: %+v", note)
	}
	if _, note := splitStudyNote(`{"reply":"可以","later":"不懂投票"}`, "我只数前三个。"); note.Later != "" {
		t.Fatalf("model invented a reminder: %+v", note)
	}
	if _, note := splitStudyNote(`{"reply":"可以","later":"下次再讲距离"}`, "我只数前三个。下次再讲距离。"); note.Later != "下次再讲距离" {
		t.Fatalf("valid quoted reminder lost: %+v", note)
	}
}

func TestStudyOptionalNotesDoNotBlockTeaching(t *testing.T) {
	reply, n := splitStudyNote(`{"attempt":"这幅图怎么来的？","reply":"把两列数据作为坐标。","later":[],"explanation":{}}`, "这幅图怎么来的？")
	if reply != "把两列数据作为坐标。" || n.Attempt != "" || n.Later != "" || n.Explanation != "" {
		t.Fatal(reply, n)
	}
	_, n = splitStudyNote(`{"reply":"好","later":"留到下次"}`, "这次讲，不要留到下次。")
	if n.Later != "" {
		t.Fatal(n)
	}
}

func TestStudyLegacyMalformedEscapesKeepReply(t *testing.T) {
	q := "请解释老师刚才的例子"
	cases := []struct{ raw, want string }{
		{`{"reply":"说明代码 fmt.Println(\"hi\")。","attempt":false}`, `说明代码 fmt.Println("hi")。`},
		{`{"reply":"示例：C:\math\notes"}`, `示例：C:\math\notes`},
		{`{"reply":"勾股定理。","later":"\q"}`, `勾股定理。`},
		{"普通 Markdown 讲解", "普通 Markdown 讲解"},
	}
	for _, tc := range cases {
		got, _ := splitStudyNote(tc.raw, q)
		if got != tc.want {
			t.Fatalf("raw %q: got %q want %q", tc.raw, got, tc.want)
		}
	}
}

func TestStudyMarkedFormatPreservesMarkdownAndNotes(t *testing.T) {
	body := "先看代码：\n\n```go\nfmt.Println(\"hi\")\n<!--aporis:study-note-->\n```\n\n公式 $E=mc^2$，路径 `C:\\math\\notes`。\n\n> 引号「例子」"
	raw := body + "\n\n" + studyNoteMarker + "\n" +
		`{"attempt":"我只数前三个","later":"下次再讲距离。","explanation":"公式 $E=mc^2$"}`
	q := "我只数前三个。下次再讲距离。"
	gotBody, note := splitStudyNote(raw, q)
	if gotBody != body {
		t.Fatalf("body changed:\n%q\nwant:\n%q", gotBody, body)
	}
	if note.Attempt != "我只数前三个" || note.Later != "下次再讲距离。" || note.Explanation != "公式 $E=mc^2$" {
		t.Fatalf("note mismatch: %+v", note)
	}
	// Malformed annotation must not discard the lesson body.
	gotBody, note = splitStudyNote(body+"\n"+studyNoteMarker+"\n{\"attempt\":\"\\q\"", q)
	if gotBody != body || note.Later != "下次再讲距离" {
		t.Fatalf("malformed note lost body or fallback: %q %+v", gotBody, note)
	}
}

func TestStudyStreamIsolatesMarkerAcrossChunks(t *testing.T) {
	body := "第一段：代码\n\n```python\nprint(\"a\")\n" + studyNoteMarker + "\n```\n\n公式 $x^2+1$，路径 C:\\math\\notes，引号\"好\"。"
	raw := body + "\n" + studyNoteMarker + "\n" +
		`{"attempt":"我只数前三个","later":"下次再讲距离。","explanation":"公式 $x^2+1$"}`
	provider := &ptProvider{stream: func(_ llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
		runes := []rune(raw)
		for i := 0; i < len(runes); {
			n := 1 + (i % 3)
			if i+n > len(runes) {
				n = len(runes) - i
			}
			if err := onChunk(llm.StreamChunk{Delta: string(runes[i : i+n])}); err != nil {
				return llm.Response{Content: raw}, err
			}
			i += n
		}
		return llm.Response{Content: raw, FinishReason: "stop"}, nil
	}}
	tutor := &Tutor{cfg: TutorConfig{Provider: provider}}
	var chunks []string
	generated, note, err := tutor.generateStudy(context.Background(), nil, "我只数前三个。下次再讲距离。", func(chunk llm.StreamChunk) error {
		if chunk.Delta != "" {
			chunks = append(chunks, chunk.Delta)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	streamed := strings.Join(chunks, "")
	if strings.Count(streamed, studyNoteMarker) != 1 || strings.Contains(streamed, `"attempt"`) {
		t.Fatalf("annotation leaked: %q", streamed)
	}
	if strings.TrimSpace(streamed) != body || generated.Content != body {
		t.Fatalf("stream/body mismatch:\n%q\n%q\nwant:\n%q", streamed, generated.Content, body)
	}
	if note.Attempt != "我只数前三个" || note.Later != "下次再讲距离。" || note.Explanation != "公式 $x^2+1$" {
		t.Fatalf("note mismatch: %+v", note)
	}
	if len(provider.Calls()) != 1 {
		t.Fatalf("expected one model call, got %d", len(provider.Calls()))
	}
}

func TestStudyChatOnlyAndNoRetry(t *testing.T) {
	raw := "仅 Chat 的纯文本讲解\n" + studyNoteMarker + `{"later":"留到下次"}`
	provider := &ptProvider{chat: func(req llm.Request) (string, error) {
		if req.ResponseFormat != nil {
			t.Fatal("study must not request JSON mode")
		}
		return raw, nil
	}}
	tutor := &Tutor{cfg: TutorConfig{Provider: provider}}
	generated, note, err := tutor.generateStudy(context.Background(), nil, "不要留到下次。", nil)
	if err != nil {
		t.Fatal(err)
	}
	if generated.Content != "仅 Chat 的纯文本讲解" || note.Later != "" || len(provider.Calls()) != 1 {
		t.Fatalf("chat-only result: %q %+v calls=%d", generated.Content, note, len(provider.Calls()))
	}

	boom := errors.New("cancelled")
	failing := &ptProvider{chat: func(llm.Request) (string, error) { return "", boom }}
	tutor = &Tutor{cfg: TutorConfig{Provider: failing}}
	if _, _, err := tutor.generateStudy(context.Background(), nil, "问", nil); !errors.Is(err, boom) {
		t.Fatalf("expected original error, got %v", err)
	}
	if len(failing.Calls()) != 1 {
		t.Fatalf("must not retry: %d", len(failing.Calls()))
	}
}

func TestStudyVisibleJSONAndLegacyEnvelope(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`{"reply":"可见","attempt":"保密"}`, "可见"},
		{"```json\n" + `{"reply":"可见","later":"保密"}` + "\n```", "可见"},
		{`{"x":3}`, `{"x":3}`},
		{"```json\n{}\n```\n空对象。", "```json\n{}\n```\n空对象。"},
		{"{1,2} 表示集合", "{1,2} 表示集合"},
		{"正文\n" + studyNoteMarker + "  " + `{"later":"保密"}`, "正文"},
	} {
		f := newStudyStreamFilter()
		var shown string
		for _, r := range tc.raw {
			shown += f.Write(string(r))
		}
		shown += f.Finish()
		body, _ := splitStudyNote(tc.raw, "")
		if body != tc.want || strings.TrimSpace(shown) != body {
			t.Errorf("%q final=%q stream=%q", tc.raw, body, shown)
		}
	}
}
