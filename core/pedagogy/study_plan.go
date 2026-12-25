package pedagogy

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/llm"
)

// StudyPlan 是纯学习场景的后台工具计划。PlanStudy 只做本地路由与受保护的
// 联网查询提取，不执行代码、不访问网络、不重写学生原问题。
type StudyPlan struct {
	Tool          string
	Query         string
	Code          string
	Unavailable   bool
	ModelSelected bool
}

const (
	studyPlanToolLesson    = "lesson"
	studyPlanToolCalculate = "calculate"
	studyPlanToolWine      = "wine"
	studyPlanToolDemo      = "demo"
	studyPlanToolCode      = "code"
	studyPlanToolSearch    = "search"
	studyPlanToolReview    = "review"
	StudyPlanPractice      = "practice"
	StudyPlanPaper         = "paper"

	studyPlanModelTimeout = 3 * time.Second
)

var (
	studyPlanNegatedRunRe = regexp.MustCompile(`(?i)(?:不要|不用|无需|不必|禁止|勿|先不|暂不|停止|取消|不想|不|别)(?:再|真的|帮我|给我|去|立刻|马上|现在|尝试|试着|实际|自己|随便|乱|偷偷|打算|准备|想|离线)?(?:运行|执行|跑|做|演示|实验|验证|计算|算|生成|制定|写|复习)`)
	studyPlanEnglishNegRe = regexp.MustCompile(`(?i)\b(?:don't|do not|never|no need to|stop|cancel)\s+(?:\w+\s+){0,2}(?:run|execute|demo|demonstrate|experiment|verify|calculate|generate|code)\b`)
	studyPlanChooseExpRe  = regexp.MustCompile(`(?:选(?:个|一个|择一个|哪种|哪个)?|推荐(?:个|一个)?|该做哪个|做哪个)实验`)
	studyPlanVerifyExpRe  = regexp.MustCompile(`(?:实际|动手|实验|实测)?验证.{0,16}(?:影响|效果|作用|区别|结果)|实际验证|验证一下|实际跑|实测|实验验证|动手验证`)
)

// PlanStudy 返回学习场景的工具路由。默认使用无需模型的确定性规则，保留
// 原问题给主控；只有模糊且明确要求实际验证的少量请求才允许调用一次同一
// provider 在 lesson/demo/wine 中选择，且只接受严格单个枚举。
func PlanStudy(ctx context.Context, provider llm.Provider, question string, canSearch bool) StudyPlan {
	if ctx == nil {
		ctx = context.Background()
	}
	raw := strings.TrimSpace(question)
	if raw == "" {
		return StudyPlan{Tool: studyPlanToolLesson}
	}
	if plan, ok := PlanPractice(raw); ok {
		return plan
	}
	lower := strings.ToLower(raw)

	// 1. 显式要求执行并附 Markdown 三反引号代码块：只提取代码交给主控。
	if strings.Contains(raw, "```") {
		// Only prose outside a fenced snippet may request its execution.
		start := strings.Index(raw, "```")
		tail := raw[start+3:]
		end := strings.Index(tail, "```")
		if end < 0 || strings.Contains(tail[end+3:], "```") {
			return StudyPlan{Tool: studyPlanToolLesson}
		}
		outside := strings.ToLower(raw[:start] + " " + tail[end+3:])
		if plan, ok := studyPlanCode(raw, outside); ok {
			return plan
		}
		return StudyPlan{Tool: studyPlanToolLesson}
	}

	// 2. 出网保护：只使用 grounding 提取的最小公开查询，绝不发送原问句。
	if plan, ok := studyPlanSearch(raw, canSearch); ok {
		return plan
	}

	// 3. 复习计划等显式规划请求。
	if studyPlanReview(lower) {
		return StudyPlan{Tool: studyPlanToolReview}
	}

	// 4. 考试/测验题与普通 how-to 问题不当作本地工具。
	// 明确的两点欧氏距离验算即使提到“作业”也允许计算，但其它考试限制不变。
	if studyPlanHowTo(lower) {
		return StudyPlan{Tool: studyPlanToolLesson}
	}
	if studyPlanExamBlocked(lower) {
		homeworkCalc := studyPlanHasAny(lower, "作业") &&
			!studyPlanExamBlockedStrict(lower) &&
			!studyPlanNegatedRun(lower) &&
			!studyPlanHasAny(lower, "怎么算", "如何算", "怎样算", "怎么求", "如何求") &&
			LearningToolEvidence(raw) != ""
		if !homeworkCalc {
			return StudyPlan{Tool: studyPlanToolLesson}
		}
		return StudyPlan{Tool: studyPlanToolCalculate}
	}

	// A request for measured accuracy cannot be met with the four-point demo.
	if studyPlanDemo(lower) && studyPlanHasAny(lower, "真实数据", "实际数据", "分类准确率", "测试准确率", "准确率变化", "准确率对比") {
		return StudyPlan{Tool: studyPlanToolWine}
	}
	// 5. 仅模糊的“选个实验并实际验证”请求允许一次受约束模型选择。
	if studyPlanAmbiguousChoice(lower) && studyPlanHasAny(lower, "knn", "k近邻", "k-近邻") && studyPlanHasAny(lower, "标准化", "z-score") {
		if choice, ok := studyPlanSelectWithModel(ctx, provider, raw); ok {
			return StudyPlan{Tool: choice, ModelSelected: true}
		}
		return StudyPlan{Tool: studyPlanToolLesson}
	}

	// 6. Wine/红酒 KNN 实验、普通 KNN 固定标准化演示。
	if studyPlanWine(lower) {
		return StudyPlan{Tool: studyPlanToolWine}
	}
	if studyPlanDemo(lower) {
		return StudyPlan{Tool: studyPlanToolDemo}
	}

	// 7. 明确计算/验算请求。
	if !studyPlanNegatedRun(lower) && LearningToolEvidence(raw) != "" {
		return StudyPlan{Tool: studyPlanToolCalculate}
	}

	return StudyPlan{Tool: studyPlanToolLesson}
}

func studyPlanHasAny(s string, keys ...string) bool {
	for _, k := range keys {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

func studyPlanNegatedRun(lower string) bool {
	s := strings.NewReplacer(
		"要不要", "",
		"特别", "",
		"区别", "",
		"分别", "",
		"类别", "",
		"别的", "",
	).Replace(lower)
	return studyPlanNegatedRunRe.MatchString(s) || studyPlanEnglishNegRe.MatchString(s)
}

func studyPlanOnlyExplain(lower string) bool {
	return studyPlanHasAny(lower,
		"只解释", "仅解释", "只讲解", "仅讲解", "只说明", "仅说明",
		"只分析", "仅分析", "只要解释", "只需要解释", "只告诉我", "只回答",
		"explain only", "just explain", "only explain",
	)
}

func studyPlanHowTo(lower string) bool {
	if !studyPlanHasAny(lower,
		"如何运行", "怎么运行", "怎样运行", "如何执行", "怎么执行",
		"怎么跑", "如何跑", "怎样跑", "怎么操作", "如何操作",
		"如何做实验", "怎么做实验", "如何验证", "怎么验证",
		"如何演示", "怎么演示", "如何计算", "怎么计算", "怎样计算",
	) {
		return false
	}
	// “帮我讲一下实验怎么跑”里的“帮我”修饰讲解，不是执行指令；
	// 只有明确指向运行/实验/验证的动作才覆盖 how-to 讲解。
	return !studyPlanHasAny(lower,
		"帮我运行", "帮我执行", "帮我跑", "帮我做实验", "帮我做个实验",
		"请运行", "请执行", "直接运行", "运行一下", "跑一下", "跑一跑",
		"执行一下", "做个实验", "做实验", "实际验证", "演示一下",
		"实验一下", "验证一下", "试试", "试一下",
	)
}

func studyPlanExamBlocked(lower string) bool {
	return studyPlanExamBlockedStrict(lower) || studyPlanHasAny(lower, "作业")
}

func studyPlanExamBlockedStrict(lower string) bool {
	return studyPlanHasAny(lower,
		"考试", "测验", "试卷", "会考", "考不考", "考点", "题型",
		"选择题", "判断题", "填空题", "解答题", "这道题",
		"题目", "习题", "真题", "试题", "考题", "解题", "答案",
	)
}

func studyPlanDistanceEvidence(question string) bool {
	_, ok := learningToolDistance(question)
	return ok
}

func studyPlanTeaching(lower string) bool {
	return studyPlanHasAny(lower,
		"讲解", "解释", "讲讲", "讲一下", "说说", "介绍一下", "介绍",
		"是什么", "什么是", "什么叫", "为什么", "为何", "原理", "概念",
		"定义", "区别", "含义", "怎么理解", "如何理解", "举例", "例子",
	)
}

func studyPlanStrongRun(lower string) bool {
	if studyPlanHasAny(lower,
		"运行", "执行", "跑一下", "跑一跑", "跑个", "跑跑", "跑这段", "跑起来",
		"试跑", "跑 ", "实测", "动手", "演示", "验证一下", "实际验证", "验证下",
		"做一下", "做个", "做个实验", "做实验", "做一次实验", "实验一下",
		"试试", "试一下", "试一试", "对比一下", "对比实验", "模拟一下", "操作一下",
	) {
		return true
	}
	if strings.Contains(lower, "跑") && studyPlanHasAny(lower, "实验", "knn", "标准化", "wine", "红酒") {
		return true
	}
	return studyPlanHasAny(lower, "run ", "run this", "execute", "demo", "experiment", "verify", "try ")
}

// ---------- code ----------

var (
	studyPlanRunCueRe   = regexp.MustCompile(`(?:帮我|请帮我|请你|请|给我|为我|替我|麻烦你?|能不能|可不可以|能否|你可以|你能|你帮我|帮忙)(?:再|直接|马上|现在|实际|试试|试着|离线)?(?:运行|执行|跑(?:一下|一跑|这段|这个)?|试跑)`)
	studyPlanBareRunRe  = regexp.MustCompile(`(?:^|[，。；;：:!！\s])(?:离线)?(?:运行|执行|跑一下|跑一跑|跑跑|试跑|运行一下|执行一下)(?:这段|这个|它|代码|一下|并|然后|再|看看|解释)?`)
	studyPlanCodeDescRe = regexp.MustCompile(`(?:运行|执行|跑|做).{0,16}(?:时|的时候|后|之后|完|以后).{0,16}(?:出了?错|出错|报错|失败|错误|异常|问题|崩溃|卡住|没反应|不工作)|(?:我|刚才|之前|刚刚).{0,12}(?:运行|执行|跑).{0,16}(?:出了?错|出错|报错|失败|错误|异常|问题)|(?:运行|执行)(?:时|的时候)?(?:出了?错|出错|报错|失败)`)
)

func studyPlanCode(question, lower string) (StudyPlan, bool) {
	code, ok := studyPlanExtractCode(question)
	if !ok {
		return StudyPlan{}, false
	}
	if studyPlanNegatedRun(lower) || studyPlanOnlyExplain(lower) || studyPlanHowTo(lower) {
		return StudyPlan{}, false
	}
	explicitCue := studyPlanRunCueRe.MatchString(lower)
	if !explicitCue && studyPlanCodeDescRe.MatchString(lower) {
		return StudyPlan{}, false
	}
	if !explicitCue {
		explicitCue = studyPlanBareRunRe.MatchString(lower) ||
			studyPlanHasAny(lower, "run ", "run this", "execute")
	}
	if !explicitCue {
		return StudyPlan{}, false
	}
	return StudyPlan{Tool: studyPlanToolCode, Code: code}, true
}

func studyPlanExtractCode(question string) (string, bool) {
	start := strings.Index(question, "```")
	if start < 0 {
		return "", false
	}
	rest := question[start+3:]
	end := strings.Index(rest, "```")
	if end < 0 {
		return "", false
	}
	block := rest[:end]
	if nl := strings.IndexByte(block, '\n'); nl >= 0 {
		switch strings.ToLower(strings.TrimSpace(block[:nl])) {
		case "", "python", "py", "starlark", "star":
		default:
			return "", false
		}
		// Markdown 围栏首行是语言/信息串，代码从下一行开始。
		block = block[nl+1:]
	}
	code := strings.TrimSpace(block)
	if code == "" {
		return "", false
	}
	return code, true
}

// ---------- search ----------

func studyPlanSearch(question string, canSearch bool) (StudyPlan, bool) {
	pq := grounding.AnalyzePublicQuery(question)
	if !pq.Requested || pq.Refused {
		return StudyPlan{}, false
	}
	if strings.TrimSpace(pq.Query) == "" {
		if !canSearch {
			return StudyPlan{Tool: studyPlanToolLesson, Unavailable: true}, true
		}
		return StudyPlan{}, false
	}
	if !canSearch {
		return StudyPlan{Tool: studyPlanToolLesson, Unavailable: true}, true
	}
	return StudyPlan{Tool: studyPlanToolSearch, Query: pq.Query}, true
}

// ---------- review ----------

func studyPlanReview(lower string) bool {
	if studyPlanNegatedRun(lower) || studyPlanHowTo(lower) {
		return false
	}
	if !studyPlanHasAny(lower,
		"复习计划", "复习安排", "复习提纲", "复习规划", "复习方案",
		"学习计划", "学习规划", "review plan", "study plan",
	) {
		return false
	}
	strongAction := studyPlanHasAny(lower,
		"生成", "制定", "做", "写", "安排", "规划", "列", "整理", "出", "搞",
	)
	if studyPlanTeaching(lower) && !strongAction {
		return false
	}
	return strongAction || studyPlanHasAny(lower, "帮我", "给我", "来一个")
}

// ---------- wine / demo ----------

var studyPlanWineMeasureRe = regexp.MustCompile(`(?:分类|测试|预测)?(?:准确率|精度|正确率)|分类(?:实验|对比)|准确率(?:对比|变化)`)

func studyPlanWine(lower string) bool {
	if !studyPlanHasAny(lower, "wine", "红酒", "葡萄酒") || !studyPlanHasAny(lower, "knn", "k近邻", "k-近邻", "k 近邻") {
		return false
	}
	if studyPlanNegatedRun(lower) || studyPlanHowTo(lower) {
		return false
	}
	if studyPlanStrongRun(lower) {
		return true
	}
	if !studyPlanWineMeasureRe.MatchString(lower) {
		return false
	}
	// 明确请求做 Wine KNN 分类/准确率实验时，即使没提“标准化”也选 wine；
	// 纯讲解、问结果或题目/作业描述不触发。
	if studyPlanHasAny(lower,
		"为什么", "为何", "怎么", "怎样", "如何", "什么", "原理", "概念", "定义",
		"含义", "区别", "是多少", "结果", "讲解", "解释", "讲讲", "说说", "介绍",
		"题目", "作业", "试卷", "考题", "习题", "实验报告", "实验目的", "论文", "课程设计",
		"不要", "不用", "别跑", "别做", "先别", "不做", "不跑",
	) {
		return false
	}
	return studyPlanHasAny(lower,
		"帮我", "请帮", "运行", "跑", "做", "测试", "测一下", "实验", "对比", "验证",
		"看看", "试试", "试一下", "实际",
	)
}

func studyPlanDemo(lower string) bool {
	if !studyPlanHasAny(lower, "knn", "k近邻", "k-近邻", "k 近邻") {
		return false
	}
	if !studyPlanHasAny(lower, "标准化", "z-score", "zscore") {
		return false
	}
	if studyPlanNegatedRun(lower) || studyPlanHowTo(lower) {
		return false
	}
	return studyPlanStrongRun(lower)
}

// ---------- calculate ----------

// ---------- constrained model selection ----------

func studyPlanAmbiguousChoice(lower string) bool {
	if studyPlanNegatedRun(lower) || studyPlanHowTo(lower) || studyPlanExamBlocked(lower) || studyPlanOnlyExplain(lower) {
		return false
	}
	if studyPlanHasAny(lower, "wine", "红酒") {
		return false
	}
	if !studyPlanChooseExpRe.MatchString(lower) {
		return false
	}
	return studyPlanVerifyExpRe.MatchString(lower)
}

type studyPlanModelResult struct {
	resp llm.Response
	err  error
}

func studyPlanSelectWithModel(ctx context.Context, provider llm.Provider, question string) (string, bool) {
	if provider == nil || ctx.Err() != nil {
		return "", false
	}
	callCtx, cancel := context.WithTimeout(ctx, studyPlanModelTimeout)
	defer cancel()

	temp := 0.0
	req := llm.Request{
		Messages: []llm.Message{
			llm.SystemMessage("你是学习工具路由器。只能在 lesson、demo、wine 三个本地选项中选择一个。讲解选 lesson，四个样本的标准化示例选 demo，真实 UCI Wine 分类准确率比较选 wine。只输出一个单词：lesson 或 demo 或 wine。禁止输出解释、标点、代码、参数、命令、网址，也不要改写学生问题。"),
			llm.UserMessage(question),
		},
		Temperature: &temp,
		MaxTokens:   8,
	}

	ch := make(chan studyPlanModelResult, 1)
	go func() {
		resp, err := provider.Chat(callCtx, req)
		ch <- studyPlanModelResult{resp: resp, err: err}
	}()

	select {
	case <-callCtx.Done():
		return "", false
	case result := <-ch:
		if result.err != nil {
			return "", false
		}
		// 只接收单个严格枚举；任何额外文本、代码、标点或其它工具名都回落。
		switch strings.TrimSpace(result.resp.Content) {
		case studyPlanToolLesson:
			return studyPlanToolLesson, true
		case studyPlanToolDemo:
			return studyPlanToolDemo, true
		case studyPlanToolWine:
			return studyPlanToolWine, true
		default:
			return "", false
		}
	}
}

// Only an explicit request can create a graded activity. Questions about how
// questions are made, quotations or requests for an explanation stay in chat.
// Negation of the action ("先别出题") stays chat; a condition on the item
// ("不用标准化") or a side instruction ("先别给提示") remains practice intent.
const practiceQuantity = `[0-9一两二三四五六七八九十几多]*[道个套份组]`
const practiceTopic = `[^，。！？?；;“”「」]{0,40}`

var practiceRequest = regexp.MustCompile(`^(?:老师|请|现在|直接|麻烦|能不能|可不可以|可以|能否|你能|你可以|帮忙|我想|我要|再|帮我|给我|为我|替我)*(?:` +
	`出题|出` + practiceQuantity + practiceTopic + `题|练(?:习)?(?:` + practiceQuantity + `)?` + practiceTopic + `题|` +
	`(?:来|给我|我要|我想)` + practiceQuantity + practiceTopic + `题|` +
	`考考?我(?:` + practiceTopic + `(?:部分|内容|知识点|章节|题)|[A-Za-z0-9+.-]+)?` +
	`)(?:吧|好吗|吗|可以吗)?[！。!？?]*$`)

var (
	practiceClauseSplitRe = regexp.MustCompile(`[，,；;。]+`)
	practicePoliteTailRe  = regexp.MustCompile(`^(?:谢谢|谢了|拜托了?|可以吗|好吗|行吗|吧)[！!？?]*$`)
	practiceMetaRe        = regexp.MustCompile(`出题(?:的时候|时|前|过程|过程中|方式|原则|要求|方面|这件事|这个事)|出题的`)
	practiceNegatedActRe  = regexp.MustCompile(`(?:不要|不用|不必|无需|不想|不需要|不能|不可以|停止|取消|先别|暂不|别|勿|不)(?:再|真的|帮我|给我|为我|替我|去|立刻|马上|现在)?(?:出题|出(?:一?[道个]|几[道个]|[0-9]+[道个]|[^，。！？?；;]{0,12}?)?题|练(?:习)?(?:一?[道个]|几[道个]|[0-9]+[道个]|[^，。！？?；;]{0,12}?)?题|考考?我)`)
)

func practiceSideClauseOK(c string) bool {
	if practiceMetaRe.MatchString(c) || practiceNegatedActRe.MatchString(c) {
		return false
	}
	// 独立问答、解释、条件假设、延迟等待或元讨论不能附在立即出题请求旁。
	return !studyPlanHasAny(c,
		"为什么", "为何", "怎么", "怎样", "如何", "什么", "是否", "能否",
		"可不可以", "能不能", "吗", "？", "?", "解释", "讲解", "讲讲",
		"说说", "介绍", "原理", "概念", "定义", "含义", "区别", "是什么",
		"什么意思", "注意", "考虑",
		"等我", "等你", "等到", "等下", "等一下", "等会", "等一会儿", "待会", "待会儿",
		"稍后", "回头", "之后再", "以后再", "下次再", "明天再", "晚点", "再说",
		"假设", "假如", "如果", "要是", "倘若", "万一", "我说的是", "当我说", "只要我",
	)
}

func PlanPractice(question string) (StudyPlan, bool) {
	q := strings.Join(strings.Fields(question), "")
	// “问题”可能是题目内容的一部分（如“关于最短路径问题的选择题”），
	// 不能整句拒绝；只拦截真正的元提问与“出题前”前置讨论。
	if q == "" || strings.HasSuffix(q, "问题") ||
		strings.Contains(q, "出题前") || strings.Contains(q, "出题的") ||
		practiceMetaRe.MatchString(q) {
		return StudyPlan{}, false
	}
	clauses := practiceClauseSplitRe.Split(q, -1)
	requestFound := false
	var requestClause string
	for _, c := range clauses {
		if c == "" || practicePoliteTailRe.MatchString(c) {
			continue
		}
		if practiceMetaRe.MatchString(c) || practiceNegatedActRe.MatchString(c) {
			return StudyPlan{}, false
		}
		if practiceRequest.MatchString(c) {
			if requestFound {
				// 多个独立出题分句不在这里猜多题，交由单一整句规则处理。
				return StudyPlan{}, false
			}
			requestFound = true
			requestClause = c
			continue
		}
		if !practiceSideClauseOK(c) {
			return StudyPlan{}, false
		}
	}
	if !requestFound {
		return StudyPlan{}, false
	}
	if multipleQuestions.MatchString(requestClause) {
		return StudyPlan{Tool: StudyPlanPaper}, true
	}
	return StudyPlan{Tool: StudyPlanPractice}, true
}

var multipleQuestions = regexp.MustCompile(`([两二三四五六七八九十几多]|[2-9]|[0-9]{2,})[道个题]|一[组套份]`)
