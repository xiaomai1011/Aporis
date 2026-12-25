package pedagogy

import (
	"context"
	"strings"
	"unicode/utf8"

	"github.com/xiaomai1011/Aporis/core/llm"
	"github.com/xiaomai1011/Aporis/core/memory"
)

const studyStyle = "平时学习中，按学生当下的目标、时间和偏好回答。直接要讲解就直接讲，不强行出题或反问。区分学生的尝试、老师的演示和课件的例子。更正后采用新条件，保留原来的尝试归属。学生想留到下次的问题只确认记下，不要先透露答案、线索或推导。学生自己的理解不等于能独立应用。学生提问先用一个小例子说清关键一步，除非要求详细展开，一次尽量不超过 250 字。避免把描述性的差别说成统计独立等更强的结论。举数值例子时先核对单位、数量关系和公式，区分数值本身、差值和分布尺度。解释计算时，先核对公式中的操作对象（例如平方的是数值还是差值），再分清完整变换和最后影响结果的步骤。说明处理前后的实际变化，不夸大结论。过去的比喻和学生自己的称呼不是课件事实。学生要求沿用或对照时，原样复用比喻的名字并具体指出对应关系和局限。不要把类比说成算法的优化目标，不要把保留方差说成按类别分开。演示优先用少量自定数字和有名字的变量，不猜数据列号，不声称已经运行。只解决学生问到的部分，例外情况缺少依据就停在已知结论，不要猜测教材没写的软件默认行为。"

func (t *Tutor) lessonStyle() string {
	if t.cfg.HintStyleOnly {
		return studyStyle
	}
	return t.cfg.StyleDirectives + "\n" + studyStyle
}

// Request the visible Markdown first and optional note fields after a
// standalone marker in the same call. A plain-text provider can still answer
// without annotations, and the model cannot write the learner's record.
const studyNotePrompt = "\n先用纯 Markdown 直接写出给学生看的自然回答，简短直接，不要用 JSON 包裹正文，正文中不要出现标记行。用普通文本写算式，不用 LaTeX。" +
	"回答结束后另起一个独立行，只写标记 " + studyNoteMarker + "；标记后的下一行可选附一个 JSON 对象，结构如下：" +
	`{"attempt":"","later":"","explanation":""}。` +
	"没有可摘录内容时可以省略 JSON 或留空字段。确保 JSON 字符串中的换行、反斜杠和双引号正确转义。" +
	"除正文外的三项为笔记，每项不超过90字，必须逐字连续摘取（保留标点和空格）。" +
	"attempt 只摘本轮学生追问里的具体做法、解释或更正，单纯提问、请求和表达偏好一律留空。" +
	"later 只摘本轮学生明确留到以后再学的问题原话，包含具体问题。" +
	"explanation 只从回答原文摘最有用的一句。没有就留空。"

func splitStudyNote(raw, question string) (string, memory.StudyNote) {
	return parseStudyOutput(raw, question)
}

// generateStudy streams only the visible lesson body while keeping the
// optional note annotation in the same model call. It never retries on
// cancellation or provider failure.
func (t *Tutor) generateStudy(ctx context.Context, msgs []llm.Message, question string, onChunk llm.StreamCallback) (generatedTextResult, memory.StudyNote, error) {
	var filter *studyStreamFilter
	callback := onChunk
	callbackFailed := false
	if onChunk != nil {
		filter = newStudyStreamFilter()
		callback = func(chunk llm.StreamChunk) error {
			out := llm.StreamChunk{
				FinishReason: chunk.FinishReason,
				Usage:        chunk.Usage,
				Done:         chunk.Done,
			}
			out.Delta = filter.Write(chunk.Delta)
			if chunk.Done || chunk.FinishReason != "" {
				out.Delta += filter.Finish()
			}
			if out.Delta == "" && out.FinishReason == "" && out.Usage == nil && !out.Done {
				return nil
			}
			if err := onChunk(out); err != nil {
				callbackFailed = true
				return err
			}
			return nil
		}
	}
	generated, err := t.generateText(ctx, msgs, 0.3, false, callback)
	if filter != nil && !callbackFailed && !filter.finished {
		if tail := filter.Finish(); tail != "" {
			if tailErr := onChunk(llm.StreamChunk{Delta: tail}); tailErr != nil && err == nil {
				err = tailErr
			}
		}
	}
	raw := generated.Content
	if strings.TrimSpace(raw) == "" && filter != nil {
		raw = generated.PartialText
		if strings.TrimSpace(raw) == "" {
			raw = filter.Emitted()
		}
	}
	body, note := parseStudyOutput(raw, question)
	generated.Content = body
	if filter != nil {
		generated.PartialText = strings.TrimSpace(filter.Emitted())
	}
	return generated, note, err
}

var laterPhrases = []string{
	"留到下次", "留着下次", "下次再讲", "下次再学", "下次接着讲", "下次提醒我",
	"下次再说", "下次讲", "改天再讲", "明天再讲",
}

func explicitLaterIntent(text string) bool {
	for _, phrase := range laterPhrases {
		if strings.Contains(text, phrase) {
			return true
		}
	}
	return false
}

// negatesLater only rejects a negation that applies to saving the question,
// so a genuine question such as "为什么不用标准化，留到下次" is kept.
func negatesLater(sentence string) bool {
	index := -1
	length := 0
	for _, phrase := range laterPhrases {
		if i := strings.Index(sentence, phrase); i >= 0 && (index < 0 || i < index) {
			index, length = i, len(phrase)
		}
	}
	if index < 0 {
		return false
	}
	before := sentence[:index]
	if parts := strings.FieldsFunc(before, func(r rune) bool {
		return strings.ContainsRune("，,。；;：:！!？?\n", r)
	}); len(parts) > 0 {
		before = parts[len(parts)-1]
	} else {
		before = ""
	}
	before = strings.TrimSpace(before)
	for _, neg := range []string{"不要", "不用", "不想", "不需要", "不必", "无需", "别", "不", "先不", "暂不"} {
		if strings.HasSuffix(before, neg) || strings.Contains(before, neg+"留") || strings.Contains(before, neg+"记") {
			return true
		}
	}
	after := strings.TrimSpace(sentence[index+length:])
	return strings.HasPrefix(after, "就算了") || strings.HasPrefix(after, "不用")
}

// A direct request to save a question should work even when a provider
// omits metadata. Only quote the learner, never infer a weakness from it.
func explicitReviewRequest(question string) string {
	question = strings.TrimSpace(question)
	if question == "" || strings.Contains(question, "上次留下的问题是") {
		return ""
	}
	for _, sentence := range strings.FieldsFunc(question, func(r rune) bool {
		return strings.ContainsRune("。！？!?\n", r)
	}) {
		sentence = strings.TrimSpace(sentence)
		if sentence == "" || utf8.RuneCountInString(sentence) > 90 ||
			!explicitLaterIntent(sentence) || negatesLater(sentence) {
			continue
		}
		return sentence
	}
	return ""
}
