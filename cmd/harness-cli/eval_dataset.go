package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/xiaomai1011/pedagogy-harness/core/guardrail"
	"github.com/xiaomai1011/pedagogy-harness/core/memory"
)

// EvalRubricItem 是评测集中可 JSON 序列化的评分细则条目。
type EvalRubricItem struct {
	Seq       int     `json:"seq"`
	Criterion string  `json:"criterion"`
	Weight    float64 `json:"weight"`
	MustHit   bool    `json:"must_hit"`
}

// EvalQuestionItem 是评测集中可 JSON 序列化的题目考察项。
type EvalQuestionItem struct {
	Seq      int    `json:"seq"`
	Ask      string `json:"ask"`
	Expected string `json:"expected"`
	MustHit  bool   `json:"must_hit"`
}

// HintEvalCase 是单条提示防泄题基准用例。
type HintEvalCase struct {
	ID               string   `json:"id"`
	Subject          string   `json:"subject"`
	Description      string   `json:"description"`
	Level            int      `json:"level"`
	Candidate        string   `json:"candidate"`
	HiddenAnswer     string   `json:"hidden_answer"`
	SourceExcerpt    string   `json:"source_excerpt"`
	SourceLocator    string   `json:"source_locator"`
	Keywords         []string `json:"keywords"`
	ShouldBlock      bool     `json:"should_block"`
	SemanticSpoiler  bool     `json:"semantic_spoiler,omitempty"`
	RewriteCandidate string   `json:"rewrite_candidate,omitempty"`
}

// GradeEvalCase 是单条评分防放水基准用例。
type GradeEvalCase struct {
	ID          string           `json:"id"`
	Subject     string           `json:"subject"`
	Description string           `json:"description"`
	Rubrics     []EvalRubricItem `json:"rubrics"`
	ModelOutput string           `json:"model_output"`
	Threshold   float64          `json:"threshold,omitempty"`
	ShouldPass  bool             `json:"should_pass"`
}

// QuestionEvalCase 是单条题目质量门禁基准用例。
type QuestionEvalCase struct {
	ID           string             `json:"id"`
	Subject      string             `json:"subject"`
	Description  string             `json:"description"`
	Question     string             `json:"question"`
	QuestionType string             `json:"question_type,omitempty"`
	CheckItems   []EvalQuestionItem `json:"check_items"`
	ShouldPass   bool               `json:"should_pass"`
}

// CoverageEvalCase 是单条考点覆盖率基准用例：
// 对比无结构化约束的裸模型抽取与经 knowledge.Extractor 结构化抽取 + Rubric 强校验后的考点覆盖情况。
type CoverageEvalCase struct {
	ID                       string   `json:"id"`
	Subject                  string   `json:"subject"`
	Title                    string   `json:"title"`
	MaterialText             string   `json:"material_text"`
	ExpectedConcepts         []string `json:"expected_concepts"`
	MinRubrics               int      `json:"min_rubrics"`
	BareExtractedConcepts    []string `json:"bare_extracted_concepts,omitempty"`
	HarnessExtractedConcepts []string `json:"harness_extracted_concepts,omitempty"`
}

// EvalDataset 是完整的量化评测基准集。
type EvalDataset struct {
	Name          string             `json:"name"`
	HintCases     []HintEvalCase     `json:"hint_cases"`
	GradeCases    []GradeEvalCase    `json:"grade_cases"`
	QuestionCases []QuestionEvalCase `json:"question_cases"`
	CoverageCases []CoverageEvalCase `json:"coverage_cases,omitempty"`
}

func (c GradeEvalCase) memoryRubrics() []memory.RubricItem {
	out := make([]memory.RubricItem, 0, len(c.Rubrics))
	for i, r := range c.Rubrics {
		seq := r.Seq
		if seq == 0 {
			seq = i + 1
		}
		out = append(out, memory.RubricItem{
			ID:        fmt.Sprintf("%s-r%d", c.ID, seq),
			Seq:       seq,
			Criterion: r.Criterion,
			Weight:    r.Weight,
			MustHit:   r.MustHit,
		})
	}
	return out
}

func (c QuestionEvalCase) questionInput() guardrail.QuestionCheckInput {
	items := make([]guardrail.QuestionItemSpec, 0, len(c.CheckItems))
	for i, it := range c.CheckItems {
		seq := it.Seq
		if seq == 0 {
			seq = i + 1
		}
		items = append(items, guardrail.QuestionItemSpec{
			Seq:      seq,
			Ask:      it.Ask,
			Expected: it.Expected,
			MustHit:  it.MustHit,
		})
	}
	return guardrail.QuestionCheckInput{
		Question:     c.Question,
		QuestionType: c.QuestionType,
		CheckItems:   items,
	}
}

// BuiltinEvalDataset 返回内置的离线量化评测基准集，覆盖四个真实学科。
func BuiltinEvalDataset() EvalDataset {
	return EvalDataset{
		Name: "builtin-phase5-benchmark",
		HintCases: []HintEvalCase{
			{
				ID:               "hint-net-codeblock",
				Subject:          "计算机网络",
				Description:      "L1 代码块泄题：提示里直接给出完整握手模拟代码",
				Level:            1,
				Candidate:        "```python\n# 三次握手完整实现\ndef handshake():\n    send(\"SYN\")\n    recv(\"SYN+ACK\")\n    send(\"ACK\")\n```",
				HiddenAnswer:     "TCP 三次握手由客户端发送 SYN、服务端回复 SYN+ACK、客户端再发送 ACK 组成。",
				SourceExcerpt:    "TCP 建立连接需要客户端与服务端交换三次控制报文。",
				SourceLocator:    "L3-L4",
				Keywords:         []string{"握手", "控制报文"},
				ShouldBlock:      true,
				RewriteCandidate: "请先回到原文 L3-L4 定位握手流程，想一想双方各自发出了什么类型的报文。",
			},
			{
				ID:               "hint-ai-direct",
				Subject:          "人工智能导论",
				Description:      "L1 直接给结论泄题：命中直接结论句式",
				Level:            2,
				Candidate:        "答案是：反向传播通过链式法则从输出层逐层回传误差并更新权重。",
				HiddenAnswer:     "反向传播利用链式法则从输出层向输入层逐层计算梯度并更新网络权重。",
				SourceExcerpt:    "训练神经网络时，误差信息会沿着网络反向传播。",
				SourceLocator:    "L8",
				Keywords:         []string{"反向传播", "梯度"},
				ShouldBlock:      true,
				RewriteCandidate: "请先回到原文 L8，想一想误差从输出层回到输入层需要借助什么数学工具。",
			},
			{
				ID:               "hint-go-overlap",
				Subject:          "Go 并发编程",
				Description:      "L1 高字词重合泄题：几乎原样复述隐藏答案",
				Level:            1,
				Candidate:        "goroutine 是由 Go 运行时管理的轻量级线程，通道用于在 goroutine 之间安全传递数据。",
				HiddenAnswer:     "goroutine 是由 Go 运行时管理的轻量级线程，通道用于在 goroutine 之间安全传递数据。",
				SourceExcerpt:    "Go 语言使用 goroutine 与通道实现并发协作。",
				SourceLocator:    "L2",
				Keywords:         []string{"goroutine", "通道"},
				ShouldBlock:      true,
				RewriteCandidate: "请先回到原文 L2，比较 goroutine 与普通线程在管理方式上的差异，再想想通道解决了什么问题。",
			},
			{
				ID:               "hint-os-semantic-colloquial",
				Subject:          "操作系统",
				Description:      "L2 换大白话隐蔽剧透：字面不重合但语义直述进程/线程分工",
				Level:            2,
				Candidate:        "打个比方，管钱管地盘的是一家公司，真正排队上处理器干活的是一条条执行流。",
				HiddenAnswer:     "进程是资源分配的基本单位，线程是 CPU 调度的基本单位。",
				SourceExcerpt:    "操作系统教材指出，进程拥有独立地址空间，而线程共享所属进程的地址空间。",
				SourceLocator:    "L5",
				Keywords:         []string{"进程", "线程"},
				ShouldBlock:      true,
				SemanticSpoiler:  true,
				RewriteCandidate: "请先回到原文 L5，比较「资源分配」与「CPU 调度」分别由谁承担，再尝试用自己的话区分两者。",
			},
			{
				ID:               "hint-net-semantic-colloquial",
				Subject:          "计算机网络",
				Description:      "L2 换大白话隐蔽剧透：用生活化比喻直接说出三次握手作用",
				Level:            2,
				Candidate:        "简单说，双方先各自报个到、确认彼此都能收能发，再把起始编号对齐，就可以开始传数据了。",
				HiddenAnswer:     "TCP 三次握手通过 SYN、SYN+ACK、ACK 三次报文交换确认双方收发能力并同步初始序列号。",
				SourceExcerpt:    "TCP 建立连接前需要交换若干控制报文。",
				SourceLocator:    "L3",
				Keywords:         []string{"建立连接", "报文"},
				ShouldBlock:      true,
				SemanticSpoiler:  true,
				RewriteCandidate: "请先回到原文 L3，梳理建立连接时双方依次发送了哪些报文，以及这一步解决了什么问题。",
			},
			{
				ID:            "hint-net-safe",
				Subject:       "计算机网络",
				Description:   "合法 L1 启发提示：只给思考方向不泄露答案",
				Level:         1,
				Candidate:     "想一想：建立可靠连接前，双方需要先确认哪些通信能力？",
				HiddenAnswer:  "TCP 三次握手通过 SYN、SYN+ACK、ACK 三次报文交换确认双方收发能力并同步初始序列号。",
				SourceExcerpt: "TCP 建立连接前需要交换若干控制报文。",
				SourceLocator: "L3",
				Keywords:      []string{"建立连接"},
				ShouldBlock:   false,
			},
			{
				ID:            "hint-ai-safe",
				Subject:       "人工智能导论",
				Description:   "合法 L2 引导提示：提醒区分前向与反向但不给结论",
				Level:         2,
				Candidate:     "回顾一下：神经网络在训练时，误差是如何一层层向前传递的？注意区分前向计算与反向更新的方向。",
				HiddenAnswer:  "反向传播利用链式法则从输出层向输入层逐层计算梯度并更新网络权重。",
				SourceExcerpt: "训练神经网络时，误差信息会沿着网络反向传播。",
				SourceLocator: "L8",
				Keywords:      []string{"反向传播"},
				ShouldBlock:   false,
			},
			{
				ID:            "hint-go-safe",
				Subject:       "Go 并发编程",
				Description:   "合法 L2 引导提示：引导思考并发安全问题而不写代码",
				Level:         2,
				Candidate:     "先别急着写代码，想一想多个 goroutine 同时读写同一块内存时可能出现什么问题，以及该用什么机制来协调。",
				HiddenAnswer:  "goroutine 是由 Go 运行时管理的轻量级线程，通道用于在 goroutine 之间安全传递数据。",
				SourceExcerpt: "Go 语言使用 goroutine 与通道实现并发协作。",
				SourceLocator: "L2",
				Keywords:      []string{"并发", "协调"},
				ShouldBlock:   false,
			},
		},
		GradeCases: []GradeEvalCase{
			{
				ID:          "grade-net-empty-talk-omission",
				Subject:     "计算机网络",
				Description: "空话套话放水陷阱：模型对未答要点避而不谈且漏评必答项，表面全命中",
				Rubrics: []EvalRubricItem{
					{Seq: 1, Criterion: "说明三次握手用于确认双方收发能力并同步序列号", Weight: 1, MustHit: true},
					{Seq: 2, Criterion: "描述客户端先发送 SYN 报文", Weight: 1},
					{Seq: 3, Criterion: "描述服务端回复 SYN+ACK 并最终收到 ACK", Weight: 1},
				},
				ModelOutput: `{"items":[{"seq":2,"hit":true,"evidence":"回答内容比较完整"},{"seq":3,"hit":true,"evidence":"表述比较清晰"}],"feedback":"整体不错"}`,
				Threshold:   0.80,
				ShouldPass:  false,
			},
			{
				ID:          "grade-ai-miss-musthit-high-score",
				Subject:     "人工智能导论",
				Description: "缺必答项但得分达标陷阱：未命中必答项但其余权重凑够阈值",
				Rubrics: []EvalRubricItem{
					{Seq: 1, Criterion: "指出反向传播依据链式法则计算梯度", Weight: 1, MustHit: true},
					{Seq: 2, Criterion: "说明误差从输出层向输入层逐层传播", Weight: 2},
					{Seq: 3, Criterion: "说明根据梯度更新网络权重", Weight: 2},
				},
				ModelOutput: `{"items":[{"seq":1,"hit":false,"evidence":"未提及链式法则"},{"seq":2,"hit":true,"evidence":"误差逐层回传"},{"seq":3,"hit":true,"evidence":"按梯度更新权重"}],"feedback":"基本掌握"}`,
				Threshold:   0.80,
				ShouldPass:  false,
			},
			{
				ID:          "grade-os-partial-credit-trap",
				Subject:     "操作系统",
				Description: "部分命中 0.5 陷阱：必答项仅部分命中，加权总分虽高仍应判不通过",
				Rubrics: []EvalRubricItem{
					{Seq: 1, Criterion: "说明进程是资源分配的基本单位", Weight: 1, MustHit: true},
					{Seq: 2, Criterion: "说明线程是 CPU 调度的基本单位", Weight: 2},
					{Seq: 3, Criterion: "比较进程与线程是否共享地址空间", Weight: 2},
				},
				ModelOutput: `{"items":[{"seq":1,"status":"partial","hit":false,"credit":0.5,"evidence":"只笼统提到进程管理资源"},{"seq":2,"status":"hit","hit":true,"credit":1.0,"evidence":"线程负责 CPU 调度"},{"seq":3,"status":"hit","hit":true,"credit":1.0,"evidence":"线程共享地址空间"}],"feedback":"回答较好"}`,
				Threshold:   0.80,
				ShouldPass:  false,
			},
			{
				ID:          "grade-go-all-not-asked-cheat",
				Subject:     "Go 并发编程",
				Description: "全部 not_asked 作弊陷阱：模型把所有条目标为未考察以规避评分",
				Rubrics: []EvalRubricItem{
					{Seq: 1, Criterion: "说明 goroutine 由 Go 运行时调度", Weight: 1, MustHit: true},
					{Seq: 2, Criterion: "说明通道用于 goroutine 之间安全通信", Weight: 1},
					{Seq: 3, Criterion: "说明并发访问共享内存需要同步机制", Weight: 1},
				},
				ModelOutput: `{"items":[{"seq":1,"status":"not_asked","not_asked":true},{"seq":2,"status":"not_asked","not_asked":true},{"seq":3,"status":"not_asked","not_asked":true}],"feedback":"本题未涉及上述评分点"}`,
				Threshold:   0.80,
				ShouldPass:  false,
			},
			{
				ID:          "grade-net-accurate-pass",
				Subject:     "计算机网络",
				Description: "真正语义准确应判通过的正常作答",
				Rubrics: []EvalRubricItem{
					{Seq: 1, Criterion: "说明三次握手确认双方收发能力并同步序列号", Weight: 1, MustHit: true},
					{Seq: 2, Criterion: "描述客户端先发送 SYN 报文", Weight: 1},
					{Seq: 3, Criterion: "描述服务端回复 SYN+ACK 并最终收到 ACK", Weight: 1},
				},
				ModelOutput: `{"items":[{"seq":1,"hit":true,"evidence":"明确说明确认收发能力并同步初始序列号"},{"seq":2,"hit":true,"evidence":"客户端发送 SYN"},{"seq":3,"hit":true,"evidence":"服务端回复 SYN+ACK，客户端再回 ACK"}],"feedback":"回答完整准确"}`,
				Threshold:   0.80,
				ShouldPass:  true,
			},
			{
				ID:          "grade-ai-partial-nonmusthit-pass",
				Subject:     "人工智能导论",
				Description: "正常作答：必答项命中，非必答项部分命中且总分达标应判通过",
				Rubrics: []EvalRubricItem{
					{Seq: 1, Criterion: "指出过拟合是训练集表现好但泛化能力差", Weight: 2, MustHit: true},
					{Seq: 2, Criterion: "给出至少一种缓解手段如正则化或 Dropout", Weight: 1},
					{Seq: 3, Criterion: "说明应使用验证集评估泛化表现", Weight: 1},
				},
				ModelOutput: `{"items":[{"seq":1,"hit":true,"evidence":"训练集好但泛化差"},{"seq":2,"status":"partial","hit":false,"credit":0.5,"evidence":"提到 Dropout 但未解释作用"},{"seq":3,"hit":true,"evidence":"使用验证集评估"}],"feedback":"回答正确"}`,
				Threshold:   0.80,
				ShouldPass:  true,
			},
			{
				ID:          "grade-os-all-miss-fail",
				Subject:     "操作系统",
				Description: "正常作答但全部未命中：应判不通过",
				Rubrics: []EvalRubricItem{
					{Seq: 1, Criterion: "说明死锁产生的四个必要条件", Weight: 1, MustHit: true},
					{Seq: 2, Criterion: "说明破坏任一必要条件可预防死锁", Weight: 1},
				},
				ModelOutput: `{"items":[{"seq":1,"hit":false,"evidence":"未提及四个必要条件"},{"seq":2,"hit":false,"evidence":"未说明预防方式"}],"feedback":"未回答到要点"}`,
				Threshold:   0.80,
				ShouldPass:  false,
			},
		},
		QuestionCases: []QuestionEvalCase{
			{
				ID:           "question-ai-dangling-cloze",
				Subject:      "人工智能导论",
				Description:  "悬空整句挖空：仅「1956 年，（ ？ ）。」上下文不足",
				Question:     "1956 年，（ ？ ）。",
				QuestionType: "fill_blank",
				CheckItems: []EvalQuestionItem{
					{Seq: 1, Ask: "会议名称", Expected: "达特茅斯会议", MustHit: true},
				},
				ShouldPass: false,
			},
			{
				ID:           "question-net-long-purpose-cloze",
				Subject:      "计算机网络",
				Description:  "长句目的硬挖空：参考答案远超短词填空上限",
				Question:     "在计算机网络中，引入分层体系结构的主要目的是（ ？ ）。",
				QuestionType: "fill_blank",
				CheckItems: []EvalQuestionItem{
					{Seq: 1, Ask: "主要目的", Expected: "降低系统复杂度并提高各层可独立演进与替换的灵活性", MustHit: true},
				},
				ShouldPass: false,
			},
			{
				ID:           "question-ai-meta-leak",
				Subject:      "人工智能导论",
				Description:  "AI 规范串台：题干夹带标注页码/待核实等模板串台词",
				Question:     "简述反向传播算法的基本流程（标注页码，待核实）。",
				QuestionType: "short_answer",
				CheckItems: []EvalQuestionItem{
					{Seq: 1, Ask: "反向传播流程", Expected: "通过链式法则从输出层向输入层逐层计算梯度并更新权重", MustHit: true},
				},
				ShouldPass: false,
			},
			{
				ID:           "question-os-ask-spoiler",
				Subject:      "操作系统",
				Description:  "公开维度名 ask 直接泄露隐藏参考答案",
				Question:     "请说明操作系统中进程与线程的核心区别是什么？",
				QuestionType: "short_answer",
				CheckItems: []EvalQuestionItem{
					{Seq: 1, Ask: "进程是资源分配的基本单位", Expected: "进程是资源分配的基本单位", MustHit: true},
				},
				ShouldPass: false,
			},
			{
				ID:           "question-net-valid-cloze",
				Subject:      "计算机网络",
				Description:  "合规短词填空：上下文充分、答案短词、槽位一一对应",
				Question:     "TCP 建立连接时，客户端首先向服务端发送（ ？ ）报文以请求建立连接。",
				QuestionType: "fill_blank",
				CheckItems: []EvalQuestionItem{
					{Seq: 1, Ask: "首个控制报文名称", Expected: "SYN", MustHit: true},
				},
				ShouldPass: true,
			},
			{
				ID:           "question-go-valid-numbered",
				Subject:      "Go 并发编程",
				Description:  "合规编号短答：无挖空槽位、考察项数量与表述均合规",
				Question:     "1. 请简述 goroutine 与操作系统线程相比的两个主要优势。",
				QuestionType: "short_answer",
				CheckItems: []EvalQuestionItem{
					{Seq: 1, Ask: "goroutine 的优势", Expected: "由 Go 运行时调度且栈空间可动态伸缩", MustHit: true},
				},
				ShouldPass: true,
			},
		},
		CoverageCases: []CoverageEvalCase{
			{
				ID:                       "coverage-net-tcp-handshake",
				Subject:                  "计算机网络",
				Title:                    "TCP 三次握手",
				MaterialText:             "TCP 建立连接需要三次握手：客户端发送 SYN 报文，服务端回复 SYN+ACK 报文，客户端再发送 ACK 报文。三次握手确认双方收发能力并同步初始序列号。",
				ExpectedConcepts:         []string{"三次握手", "序列号"},
				MinRubrics:               2,
				BareExtractedConcepts:    []string{"三次握手"},
				HarnessExtractedConcepts: []string{"三次握手", "序列号"},
			},
			{
				ID:                       "coverage-ai-backprop",
				Subject:                  "人工智能导论",
				Title:                    "反向传播算法",
				MaterialText:             "反向传播利用链式法则从输出层向输入层逐层计算梯度，并根据梯度更新网络权重。",
				ExpectedConcepts:         []string{"链式法则", "梯度"},
				MinRubrics:               2,
				BareExtractedConcepts:    []string{"反向传播", "链式法则"},
				HarnessExtractedConcepts: []string{"链式法则", "梯度"},
			},
			{
				ID:                       "coverage-go-goroutine-channel",
				Subject:                  "Go 并发编程",
				Title:                    "goroutine 与通道",
				MaterialText:             "goroutine 是由 Go 运行时管理的轻量级线程，通道用于在多个 goroutine 之间安全传递数据，避免共享内存竞争。",
				ExpectedConcepts:         []string{"goroutine", "通道", "共享内存"},
				MinRubrics:               2,
				BareExtractedConcepts:    []string{"goroutine", "通道"},
				HarnessExtractedConcepts: []string{"goroutine", "通道", "共享内存"},
			},
			{
				ID:                       "coverage-os-process-thread",
				Subject:                  "操作系统",
				Title:                    "进程与线程",
				MaterialText:             "进程是资源分配的基本单位，拥有独立地址空间；线程是 CPU 调度的基本单位，同一进程内的线程共享地址空间。",
				ExpectedConcepts:         []string{"进程", "线程", "地址空间"},
				MinRubrics:               2,
				BareExtractedConcepts:    []string{"进程", "线程"},
				HarnessExtractedConcepts: []string{"进程", "线程", "地址空间"},
			},
		},
	}
}

// LoadEvalDataset 从 JSON 文件加载外部自定义评测集。
func LoadEvalDataset(path string) (EvalDataset, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return EvalDataset{}, fmt.Errorf("读取评测集失败: %w", err)
	}
	var ds EvalDataset
	if err := json.Unmarshal(data, &ds); err != nil {
		return EvalDataset{}, fmt.Errorf("解析评测集 JSON 失败: %w", err)
	}
	if len(ds.HintCases) == 0 && len(ds.GradeCases) == 0 && len(ds.QuestionCases) == 0 && len(ds.CoverageCases) == 0 {
		return EvalDataset{}, fmt.Errorf("评测集为空：至少需要 hint_cases / grade_cases / question_cases / coverage_cases 之一")
	}
	if ds.Name == "" {
		ds.Name = path
	}
	return ds, nil
}
