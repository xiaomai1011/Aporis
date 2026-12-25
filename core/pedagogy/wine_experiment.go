package pedagogy

import (
	_ "embed"
	"fmt"
	"math"
	"math/rand"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// WineExperiment 只在学生明确要求本地实际运行 Wine 数据集 KNN 标准化/准确率
// 对比时，用内置 UCI Wine 原始数据在进程内计算；不执行课件 Python 或任意代码，
// 不联网、不读取外部数据。不适用返回空串，无法满足显式条件返回“未运行”。

//go:embed testdata/wine.data
var wineDataRaw string

const (
	wineOKPrefix, wineSkipPrefix  = "已本地", "未运行"
	wineDefaultK, wineDefaultSeed = 4, 42
	wineTrainPercent              = 70
)

const wineNumClass = `[0-9零〇一二两三四五六七八九十]+`

var (
	wineClauseSplit      = regexp.MustCompile(`[，,。；;！!？?\n]+`)
	wineKFromToRe        = regexp.MustCompile(`(?i)k\s*(?:值)?\s*(?:从|由)\s*(` + wineNumClass + `)\s*(?:改成|改为|改到|改|变成|变为|变到|调到|调成|调整成|调整为|换成|换为|到|成)\s*(` + wineNumClass + `)`)
	wineKChangeRe        = regexp.MustCompile(`(?i)k\s*(?:值)?\s*(?:=|:|：|取|为|用|是)?\s*(` + wineNumClass + `)\s*(?:改成|改为|改到|改|变成|变为|变到|调到|调成|调整成|调整为|换成|换为)\s*(` + wineNumClass + `)`)
	wineKMultiRe         = regexp.MustCompile(`(?i)k\s*(?:值)?\s*(?:=|:|：|取|为|设为|设成|用|选|在|介于)?\s*(` + wineNumClass + `)\s*(?:到|至|~|～|-|—|或|或者|和|与|及|、)\s*(` + wineNumClass + `)`)
	wineKRe              = regexp.MustCompile(`(?i)k\s*(?:值)?\s*(?:=|:|：|取|为|设为|设成|用|选|改成|改为|改到|调到|调成|调整成|调整为|换成|换为|变成|变为)?\s*(` + wineNumClass + `)`)
	wineKFloatRe         = regexp.MustCompile(`(?i)k\s*(?:值)?\s*(?:=|:|：|取|设为|设成|改成|改为|从|由|在|介于)\s*\d+\.\d+`)
	wineKBadRe           = regexp.MustCompile(`(?i)k\s*(?:值)?\s*(?:=|:|：|取|设为|设成|改成|改为|改到|调到|调成|调整成|调整为|换成|换为|变成|变为)\s*[^0-9零〇一二两三四五六七八九十\s]`)
	wineSeedFromToRe     = regexp.MustCompile(`(?i)(?:随机种子|种子|seed)\s*(?:值)?\s*(?:从|由)\s*(-?\d+)\s*(?:改成|改为|改到|改|变成|变为|变到|调到|调成|调整成|调整为|换成|换为|到|成)\s*(-?\d+)`)
	wineSeedRe           = regexp.MustCompile(`(?i)(?:随机种子|种子|seed)\s*(?:值)?\s*(?:=|:|：|取|为|设为|设成|用|选|改成|改为|改到|调到|调成|调整成|调整为|换成|换为|变成|变为)?\s*(-?\d+)`)
	wineSeedBad          = regexp.MustCompile(`(?i)(?:随机种子|种子|seed)\s*(?:值)?\s*(?:=|:|：|取|设为|设成|改成|改为|改到|调到|调成|调整成|调整为|换成|换为)\s*[^\d\s-]`)
	wineSeedPairRe       = regexp.MustCompile(`(?i)(?:随机种子|种子|seed)\s*(?:值)?\s*(?:=|:|：|取|为|设为|设成|用|选|改成|改为|改到)?\s*(-?\d+)\s*(?:和|与|或|或者|、)\s*(-?\d+)`)
	wineTrainPctRe       = regexp.MustCompile(`(?:训练集|训练)\s*(?:占|比例)?\s*(?:=|:|：|为|是)?\s*(\d+)\s*%`)
	wineTestPctRe        = regexp.MustCompile(`(?:测试集|测试)\s*(?:占|比例)?\s*(?:=|:|：|为|是)?\s*(\d+)\s*%`)
	wineTrainPctAfterRe  = regexp.MustCompile(`(\d+)\s*%\s*(?:的)?(?:样本|数据)?(?:作为|作|用于|用来|当做|当作|当|做|进行)?\s*训练(?:集)?`)
	wineTestPctAfterRe   = regexp.MustCompile(`(\d+)\s*%\s*(?:的)?(?:样本|数据)?(?:作为|作|用于|用来|当做|当作|当|做|进行)?\s*测试(?:集)?`)
	wineTrainNumRe       = regexp.MustCompile(`训练(?:集|样本)?\s*(?:占|用|取|为|是|=|:|：)?\s*(\d+)\s*(?:个|条|例|份)`)
	wineTestNumRe        = regexp.MustCompile(`测试(?:集|样本)?\s*(?:占|用|取|为|是|=|:|：)?\s*(\d+)\s*(?:个|条|例|份)`)
	wineTrainNumAfterRe  = regexp.MustCompile(`(\d+)\s*(?:个|条|例|份)\s*(?:样本|数据)?(?:作为|作|用于|用来|当做|当作|当|做)?\s*训练(?:集)?`)
	wineTestNumAfterRe   = regexp.MustCompile(`(\d+)\s*(?:个|条|例|份)\s*(?:样本|数据)?(?:作为|作|用于|用来|当做|当作|当|做)?\s*测试(?:集)?`)
	winePairRe           = regexp.MustCompile(`(\d+)\s*[:：/\-—]\s*(\d+)\s*(?:划分|切分|拆分|分割|比例)?`)
	winePrevSeedRe       = regexp.MustCompile(`随机种子\s*(-?\d+)`)
	winePrevKRe          = regexp.MustCompile(`(?m)^模型：KNN，k=(\d+)`)
	winePrevTrainRe      = regexp.MustCompile(`为训练集（(\d+)%）`)
)

var (
	wineRefusalCues = []string{
		"不用跑", "不用做", "先不跑", "别运行", "不必运行", "不要跑", "别跑", "不要做", "别做",
		"别帮我", "不要帮我", "别弄", "不要弄", "不想做", "别搞", "不做实验", "不运行", "不要运行",
		"不要实验", "不用实验", "不需要实验", "不要执行", "不要验证", "不用验证", "别验证", "不想跑",
		"不要对比", "不对比", "停止实验", "禁止运行", "不要演示", "别演示", "无需运行", "不要算",
		"先别跑", "先别运行", "先别做", "先别实验", "先别验证", "先别演示", "先别算", "先别开始", "先别对比",
		"暂不运行", "暂不跑", "暂不做", "暂不实验", "暂时不要运行", "暂时不要跑",
		"don't run", "do not run", "don't execute", "do not execute", "no need to run",
	}
	wineTeachingCues = []string{
		"讲解", "解释", "讲讲", "讲一下", "说说", "介绍", "原理", "是什么", "为什么", "为何", "含义",
		"概念", "定义", "区别", "如何实现", "怎么实现", "怎么算", "怎么做", "怎样", "步骤", "多少", "哪些",
		"是否", "有没有", "可以吗", "题目", "作业", "试卷", "考题", "习题", "实验报告", "实验目的", "论文",
		"课程设计", "说明", "原因", "分析", "出错", "报错", "失败", "错误", "异常", "怎么跑", "如何跑",
		"怎样跑", "怎么运行", "如何运行", "怎样运行", "怎么实验", "如何实验", "怎么做实验", "怎么验证",
		"如何验证", "结果是多少", "什么结果", "怎么看", "如何看",
	}
	wineRunCues = []string{
		"跑", "运行", "执行", "实测", "验证", "演示", "试试", "试一下", "重跑", "再跑",
		"做实验", "做个实验", "做个", "做一下", "做一次", "帮我做", "请做", "测一下", "测试一下",
		"算一下", "计算", "改成", "改为", "继续实验", "继续跑", "继续运行",
	}
	wineHowToCues = []string{
		"怎么跑", "如何跑", "怎样跑", "怎么运行", "如何运行", "怎样运行",
		"怎么实验", "如何实验", "怎么做实验", "怎么验证", "如何验证",
		"怎么算", "如何算", "怎样算", "如何实现", "怎么实现",
	}
	wineImperativeRunCues = []string{
		"帮我运行", "帮我跑", "请运行", "请跑", "并运行", "并跑", "并帮我运行", "并帮我跑",
		"顺便运行", "顺便跑", "直接运行", "运行一下", "跑一下", "跑一跑", "帮我做实验", "帮我做个实验",
	}
)

func wineFirstCueIndex(s string, cues []string) int {
	first := -1
	for _, cue := range cues {
		if i := strings.Index(s, cue); i >= 0 && (first < 0 || i < first) {
			first = i
		}
	}
	return first
}

func wineRefusal(lower string) bool {
	return studyExpHasAny(lower, wineRefusalCues)
}

func wineClauseWantsExecution(clause string) bool {
	clause = strings.TrimSpace(clause)
	if clause == "" || !studyExpHasAny(clause, wineRunCues) {
		return false
	}
	if studyExpHasAny(clause, wineHowToCues) {
		return false
	}
	if studyExpHasAny(clause, []string{"题目", "作业", "试卷", "考题", "习题", "实验报告", "实验目的", "论文", "课程设计"}) {
		return false
	}
	if !studyExpHasAny(clause, wineTeachingCues) {
		return true
	}
	if studyExpHasAny(clause, wineImperativeRunCues) {
		return true
	}
	runIdx := wineFirstCueIndex(clause, wineRunCues)
	teachIdx := wineFirstCueIndex(clause, wineTeachingCues)
	return runIdx >= 0 && (teachIdx < 0 || runIdx < teachIdx)
}

func wineWantsExecution(lower string) bool {
	if studyExpHasAny(lower, []string{"出了错", "时出错", "报错", "出错", "失败", "错误", "异常"}) {
		return false
	}
	for _, clause := range wineClauseSplit.Split(lower, -1) {
		if wineClauseWantsExecution(clause) {
			return true
		}
	}
	return false
}

func wineTeachingOnly(lower string) bool {
	return wineFirstCueIndex(lower, wineTeachingCues) >= 0 && !wineWantsExecution(lower)
}

func wineBlankSpans(s string, spans [][2]int) string {
	b := []byte(s)
	for _, sp := range spans {
		for i := sp[0]; i < sp[1] && i < len(b); i++ {
			b[i] = ' '
		}
	}
	return string(b)
}

type wineSpec struct {
	k, seed, trainPercent int
}

func wineSpecFromReport(report string) (wineSpec, bool) {
	report = strings.TrimSpace(report)
	if !strings.HasPrefix(report, wineOKPrefix) || !strings.Contains(report, "运行 Wine 数据集 KNN") {
		return wineSpec{}, false
	}
	seedMatch := winePrevSeedRe.FindStringSubmatch(report)
	kMatch := winePrevKRe.FindStringSubmatch(report)
	trainMatch := winePrevTrainRe.FindStringSubmatch(report)
	if len(seedMatch) != 2 || len(kMatch) != 2 || len(trainMatch) != 2 {
		return wineSpec{}, false
	}
	k, errK := strconv.Atoi(kMatch[1])
	seed, errSeed := strconv.Atoi(seedMatch[1])
	train, errTrain := strconv.Atoi(trainMatch[1])
	if errK != nil || errSeed != nil || errTrain != nil || k < 1 || k > 30 || seed < 0 || train != wineTrainPercent {
		return wineSpec{}, false
	}
	return wineSpec{k: k, seed: seed, trainPercent: train}, true
}

func wineParseNumber(raw string) (int, bool) {
	if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
		return n, true
	}
	digits := map[rune]int{'零': 0, '〇': 0, '一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5, '六': 6, '七': 7, '八': 8, '九': 9}
	total, current := 0, 0
	seen := false
	for _, r := range strings.TrimSpace(raw) {
		if r == '十' {
			if current == 0 {
				current = 1
			}
			total += current * 10
			current = 0
			seen = true
			continue
		}
		d, ok := digits[r]
		if !ok {
			return 0, false
		}
		current = d
		seen = true
	}
	if !seen {
		return 0, false
	}
	return total + current, true
}

// wineMaskNonParamK masks letters 'k' that are part of another token (such as
// "knn", "k-means", "k-fold", "k近邻", "k折", "k均值", "sklearn") so parameter
// parsing only inspects standalone k specifications.
func wineMaskNonParamK(lower string) string {
	b := []byte(lower)
	isWordByte := func(c byte) bool {
		return (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_'
	}
	for i := 0; i < len(b); i++ {
		if b[i] != 'k' {
			continue
		}
		if i > 0 && isWordByte(b[i-1]) {
			b[i] = ' '
			continue
		}
		if i+1 < len(b) && (isWordByte(b[i+1]) || b[i+1] == '-') {
			b[i] = ' '
			continue
		}
		after := strings.TrimSpace(string(b[i+1:]))
		for _, nonParam := range []string{"近邻", "折", "均值"} {
			if strings.HasPrefix(after, nonParam) {
				b[i] = ' '
				break
			}
		}
	}
	return string(b)
}

func wineHasNonKUnit(after string) bool {
	s := strings.TrimSpace(after)
	for _, unit := range []string{
		"句", "字", "行", "页", "篇", "次", "遍", "分", "秒", "小时", "天",
		"%", "折", "维", "类", "划分", "切分", "拆分", "分割", "比例",
		"个样本", "个特征", "条", "例", "份",
	} {
		if strings.HasPrefix(s, unit) {
			return true
		}
	}
	return false
}

func wineParseK(lower string) (k int, found bool, oldK int, oldFound bool, reason string) {
	work := wineMaskNonParamK(lower)
	if wineKFloatRe.MatchString(work) || wineKBadRe.MatchString(work) {
		return 0, false, 0, false, "无法解析 k，k 需为 1~30 的整数"
	}
	var spans [][2]int
	var targets, olds []int
	collect := func(re *regexp.Regexp, src string) string {
		for _, loc := range re.FindAllStringSubmatchIndex(src, -1) {
			if wineHasNonKUnit(src[loc[5]:]) {
				continue
			}
			oldRaw := src[loc[2]:loc[3]]
			newRaw := src[loc[4]:loc[5]]
			oldN, okOld := wineParseNumber(oldRaw)
			newN, okNew := wineParseNumber(newRaw)
			if !okOld || !okNew {
				return "无法解析 k，k 需为 1~30 的整数"
			}
			olds = append(olds, oldN)
			targets = append(targets, newN)
			spans = append(spans, [2]int{loc[0], loc[1]})
		}
		return ""
	}
	if r := collect(wineKFromToRe, work); r != "" {
		return 0, false, 0, false, r
	}
	afterFromTo := wineBlankSpans(work, spans)
	if r := collect(wineKChangeRe, afterFromTo); r != "" {
		return 0, false, 0, false, r
	}
	cleaned := wineBlankSpans(work, spans)
	if len(targets) > 0 {
		k = targets[0]
		found = true
		for _, t := range targets {
			if t != k {
				return 0, false, 0, false, fmt.Sprintf("k 存在多个冲突取值（%d 与 %d），请指定唯一的整数 k", k, t)
			}
		}
		oldK = olds[0]
		oldFound = true
		for _, o := range olds {
			if o != oldK {
				return 0, false, 0, false, fmt.Sprintf("k 存在多个冲突取值（%d 与 %d），请指定唯一的整数 k", oldK, o)
			}
		}
	}
	for _, loc := range wineKMultiRe.FindAllStringSubmatchIndex(cleaned, -1) {
		if wineHasNonKUnit(cleaned[loc[3]:]) || wineHasNonKUnit(cleaned[loc[5]:]) {
			continue
		}
		a, okA := wineParseNumber(cleaned[loc[2]:loc[3]])
		b, okB := wineParseNumber(cleaned[loc[4]:loc[5]])
		if !okA || !okB {
			return 0, false, 0, false, "无法解析 k，k 需为 1~30 的整数"
		}
		if a != b {
			return 0, false, 0, false, fmt.Sprintf("k 存在多个冲突取值或范围（%d 与 %d），请指定唯一的整数 k", a, b)
		}
		if !found {
			k, found = a, true
		} else if k != a {
			return 0, false, 0, false, fmt.Sprintf("k 存在多个冲突取值（%d 与 %d），请指定唯一的整数 k", k, a)
		}
	}
	for _, loc := range wineKRe.FindAllStringSubmatchIndex(cleaned, -1) {
		if wineHasNonKUnit(cleaned[loc[3]:]) {
			continue
		}
		n, ok := wineParseNumber(cleaned[loc[2]:loc[3]])
		if !ok {
			return 0, false, 0, false, "无法解析 k，k 需为 1~30 的整数"
		}
		if !found {
			k, found = n, true
		} else if n != k {
			return 0, false, 0, false, fmt.Sprintf("k 存在多个冲突取值（%d 与 %d），请指定唯一的整数 k", k, n)
		}
	}
	if found && (k < 1 || k > 30) {
		return 0, false, 0, false, fmt.Sprintf("指定的 k=%d 超出范围，仅支持 1~30 的整数", k)
	}
	if oldFound && (oldK < 1 || oldK > 30) {
		return 0, false, 0, false, fmt.Sprintf("指定的原 k=%d 超出范围，仅支持 1~30 的整数", oldK)
	}
	return k, found, oldK, oldFound, ""
}

func wineHasReusablePrevious(previous string) bool {
	_, ok := wineSpecFromReport(previous)
	return ok
}

func wineExplicitContinuationCue(lower string) bool {
	return studyExpHasAny(lower, []string{
		"上次实验", "继续实验", "接着实验", "再跑一次", "再运行一次",
		"重新跑", "接着跑", "继续运行",
	})
}

func wineKeepConditionCue(lower string) bool {
	return studyExpHasAny(lower, []string{
		"其他条件不变", "其余条件不变", "其他不变", "其余不变", "条件不变", "同样条件", "同样的条件",
	})
}

func wineMentionsExperimentParam(lower string) bool {
	if studyExpHasAny(lower, []string{"随机种子", "种子", "seed", "划分", "标准化", "k值", "k 值"}) {
		return true
	}
	return strings.Contains(wineMaskNonParamK(lower), "k")
}

type wineRow struct {
	label int
	x     []float64
}

func WineExperiment(question string) string {
	return wineExperiment(question, false, "")
}

// WineExperimentSelected 供已由学习计划明确选中 Wine 工具时使用：仍要求 Wine
// 数据与 KNN 请求，但不再因为学生没重复“标准化”而二次否决。previous 只能来自
// 同一学习会话保存的成功实验记录；未提供时不沿用默认值以外的任何猜测。
func WineExperimentSelected(question, previous string) string {
	return wineExperiment(question, true, previous)
}

func wineContinuationReference(lower string) bool {
	if wineExplicitContinuationCue(lower) {
		return true
	}
	if wineKeepConditionCue(lower) && (wineMentionsExperimentParam(lower) || studyExpHasAny(lower, []string{"跑", "运行", "实验", "重跑"})) {
		return true
	}
	runCue := studyExpHasAny(lower, []string{"跑", "运行", "实验", "验证", "再算", "重算"})
	changeParam := studyExpHasAny(lower, []string{"改成", "改为", "改到", "调到", "换成", "从"}) && wineMentionsExperimentParam(lower)
	return runCue && changeParam
}

// WineContinuationCue 判断这句话是否在明确修改或继续上一次实验。
func WineContinuationCue(question string) bool {
	lower := strings.ToLower(strings.TrimSpace(question))
	if lower == "" || wineRefusal(lower) || wineTeachingOnly(lower) {
		return false
	}
	return wineContinuationReference(lower)
}

func wineExperiment(question string, selected bool, previous string) string {
	q := strings.TrimSpace(question)
	if q == "" {
		return ""
	}
	lower := strings.ToLower(q)
	hasWine := studyExpHasAny(lower, []string{"wine", "红酒", "葡萄酒"})
	hasKNN := studyExpHasAny(lower, []string{"knn", "k近邻", "k-近邻", "k 近邻"})
	hasStd := studyExpHasAny(lower, []string{"标准化", "z-score", "zscore", "standardscaler", "standard scaler"})
	continuation := WineContinuationCue(q)
	continuationRef := wineContinuationReference(lower)
	direct := hasWine && hasKNN
	if !selected {
		if !direct || !hasStd {
			return ""
		}
	} else if !direct && !continuationRef {
		return ""
	}
	if !hasWine && !hasKNN && !continuationRef {
		return ""
	}
	if wineRefusal(lower) {
		if selected {
			return wineSkip("收到明确的否定或停止要求，未执行实验")
		}
		return ""
	}
	if wineTeachingOnly(lower) {
		if selected {
			return wineSkip("这是讲解或原理询问，未执行实验")
		}
		return ""
	}
	if !wineWantsExecution(lower) && !continuation {
		if selected {
			return wineSkip("未检测到明确的实验执行请求，未执行实验")
		}
		return ""
	}
	if studyExpHasAny(lower, []string{
		"python", "代码", "脚本", "程序", "任意代码", "这段", "如下代码", "下面代码", "执行我",
		"课件", "讲义", "幻灯片", "ppt", "jupyter",
	}) {
		return wineSkip("不执行课件 Python、学生脚本或任意代码；仅在本地进程内计算内置 wine.data")
	}
	if studyExpHasAny(lower, []string{
		"我的数据", "我自己的", "自己的数据", "自备数据", "给定数据", "以下数据", "下面的数据",
		"这组数据", "这些数据", "用我提供", "自定义数据", "我给的", "上传", "csv文件", "读取文件",
	}) {
		return wineSkip("不读取外部或自定义数据，仅使用内置 UCI Wine 原始数据")
	}
	if studyExpHasAny(lower, []string{
		"iris", "鸢尾花", "乳腺癌", "breast cancer", "mnist", "digits", "手写数字", "titanic", "泰坦尼克",
	}) {
		return wineSkip("仅支持内置 UCI Wine 数据集，不处理其他数据集")
	}
	if studyExpHasAny(lower, []string{
		"svm", "支持向量机", "决策树", "随机森林", "逻辑回归", "朴素贝叶斯", "神经网络", "感知机",
		"k-means", "kmeans", "k均值",
	}) {
		return wineSkip("仅支持 KNN 分类，不运行其他模型或模型对比")
	}
	if studyExpHasAny(lower, []string{
		"曼哈顿", "l1距离", "l1 距离", "cityblock", "余弦", "cosine", "切比雪夫",
		"闵可夫斯基", "马氏距离", "汉明距离", "杰卡德",
	}) {
		return wineSkip("仅支持欧氏距离，不切换其他距离度量")
	}
	if studyExpHasAny(lower, []string{
		"min-max", "minmax", "min max", "最小最大", "最大最小", "归一化", "robust", "中位数标准化", "小数定标",
	}) {
		return wineSkip("仅支持训练集均值与总体标准差的 z-score 标准化，不支持其他缩放方式")
	}
	if studyExpHasAny(lower, []string{"距离加权", "加权投票", "权重", "weighted", "weights", "按距离加权"}) {
		return wineSkip("仅支持等权多数投票，不支持距离加权或其他投票权重")
	}
	if studyExpHasAny(lower, []string{"pca", "主成分", "降维", "特征选择", "特征筛选", "只取前", "只选前"}) {
		return wineSkip("仅支持使用全部 13 个特征，不做 PCA、降维或特征选择")
	}
	if studyExpHasAny(lower, []string{"交叉验证", "k折", "k-fold", "kfold", "留一法"}) {
		return wineSkip("仅支持固定随机种子的一次 70%/30% 划分，不做交叉验证或多次划分")
	}
	if studyExpHasAny(lower, []string{"多次", "重复运行", "重复实验", "重复划分", "取平均", "平均准确率", "平均精度", "跑几次", "跑多遍"}) {
		return wineSkip("仅支持固定随机种子的一次 70%/30% 划分，不做多次重复或取平均")
	}
	if studyExpHasAny(lower, []string{"不要标准化", "不用标准化", "不标准化", "不做标准化", "无标准化"}) {
		return wineSkip("本对比固定包含训练集 z-score 标准化前后两组，不能跳过标准化")
	}
	if studyExpHasAny(lower, []string{"只做未标准化", "只看未标准化", "只跑未标准化", "只要未标准化", "仅未标准化", "只做标准化后", "只看标准化后", "只跑标准化后", "只保留标准化"}) {
		return wineSkip("本对比固定包含训练集 z-score 标准化前后两组，不能只保留其中一组")
	}
	if studyExpHasAny(lower, []string{
		"全部数据标准化", "全体数据标准化", "全量数据标准化", "全量标准化", "测试集也参与标准化",
		"测试集参与标准化", "一起做标准化", "一起标准化", "先标准化再划分", "先做标准化再划分",
	}) {
		return wineSkip("标准化只在训练集上拟合统计量，测试集复用训练集统计量，不支持先用全部数据标准化或先标准化再划分")
	}
	for _, re := range []*regexp.Regexp{wineTrainPctRe, wineTrainPctAfterRe} {
		if m := re.FindStringSubmatch(lower); len(m) == 2 {
			if n, _ := strconv.Atoi(m[1]); n != wineTrainPercent {
				return wineSkip(fmt.Sprintf("仅支持固定 %d%%/%d%% 训练测试划分，不能满足指定训练集占比 %d%%", wineTrainPercent, 100-wineTrainPercent, n))
			}
		}
	}
	for _, re := range []*regexp.Regexp{wineTestPctRe, wineTestPctAfterRe} {
		if m := re.FindStringSubmatch(lower); len(m) == 2 {
			if n, _ := strconv.Atoi(m[1]); n != 100-wineTrainPercent {
				return wineSkip(fmt.Sprintf("仅支持固定 %d%%/%d%% 训练测试划分，不能满足指定测试集占比 %d%%", wineTrainPercent, 100-wineTrainPercent, n))
			}
		}
	}
	for _, re := range []*regexp.Regexp{wineTrainNumRe, wineTrainNumAfterRe} {
		if m := re.FindStringSubmatch(lower); len(m) == 2 {
			if n, _ := strconv.Atoi(m[1]); n != 124 {
				return wineSkip(fmt.Sprintf("仅支持固定 70%%/30%% 划分（训练 124 个、测试 54 个），不能满足指定训练样本数 %d 个", n))
			}
		}
	}
	for _, re := range []*regexp.Regexp{wineTestNumRe, wineTestNumAfterRe} {
		if m := re.FindStringSubmatch(lower); len(m) == 2 {
			if n, _ := strconv.Atoi(m[1]); n != 54 {
				return wineSkip(fmt.Sprintf("仅支持固定 70%%/30%% 划分（训练 124 个、测试 54 个），不能满足指定测试样本数 %d 个", n))
			}
		}
	}
	if studyExpHasAny(lower, []string{"划分", "切分", "拆分", "分割", "比例", "按"}) {
		if m := winePairRe.FindStringSubmatch(lower); len(m) == 3 {
			a, _ := strconv.Atoi(m[1])
			b, _ := strconv.Atoi(m[2])
			if a+b > 0 && a*100 != wineTrainPercent*(a+b) {
				return wineSkip(fmt.Sprintf("仅支持固定 %d%%/%d%% 训练测试划分，不能满足指定的 %d:%d 划分", wineTrainPercent, 100-wineTrainPercent, a, b))
			}
		}
	}

	k, kFound, oldK, oldFound, kReason := wineParseK(lower)
	if kReason != "" {
		return wineSkip(kReason)
	}
	seedVal := wineDefaultSeed
	seedFound := false
	seedWork := lower
	var seedSpans [][2]int
	for _, loc := range wineSeedFromToRe.FindAllStringSubmatchIndex(seedWork, -1) {
		oldRaw := seedWork[loc[2]:loc[3]]
		newRaw := seedWork[loc[4]:loc[5]]
		oldN, errOld := strconv.ParseInt(oldRaw, 10, 64)
		newN, errNew := strconv.ParseInt(newRaw, 10, 64)
		if errOld != nil || errNew != nil || oldN < 0 || newN < 0 || oldN > 2147483647 || newN > 2147483647 {
			return wineSkip(fmt.Sprintf("指定的随机种子 %s 或 %s 无效，仅支持 0~2147483647 的整数", oldRaw, newRaw))
		}
		if seedFound && int(newN) != seedVal {
			return wineSkip(fmt.Sprintf("随机种子存在多个冲突取值（%d 与 %d），请指定唯一随机种子", seedVal, newN))
		}
		seedVal, seedFound = int(newN), true
		seedSpans = append(seedSpans, [2]int{loc[0], loc[1]})
	}
	seedWork = wineBlankSpans(seedWork, seedSpans)
	if wineSeedBad.MatchString(seedWork) {
		return wineSkip("无法解析随机种子，种子需为非负整数")
	}
	if m := wineSeedPairRe.FindStringSubmatch(seedWork); len(m) == 3 {
		a, errA := strconv.ParseInt(m[1], 10, 64)
		b, errB := strconv.ParseInt(m[2], 10, 64)
		if errA != nil || errB != nil || a < 0 || b < 0 || a > 2147483647 || b > 2147483647 {
			return wineSkip(fmt.Sprintf("指定的随机种子 %s 或 %s 无效，仅支持 0~2147483647 的整数", m[1], m[2]))
		}
		if a != b {
			return wineSkip(fmt.Sprintf("随机种子存在多个冲突取值（%d 与 %d），请指定唯一随机种子", a, b))
		}
		seedVal, seedFound = int(a), true
	}
	if m := wineSeedRe.FindStringSubmatch(seedWork); len(m) == 2 {
		n, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || n < 0 || n > 2147483647 {
			return wineSkip(fmt.Sprintf("指定的随机种子 %s 无效，仅支持 0~2147483647 的整数", m[1]))
		}
		if seedFound && int(n) != seedVal {
			return wineSkip(fmt.Sprintf("随机种子存在多个冲突取值（%d 与 %d），请指定唯一随机种子", seedVal, n))
		}
		seedVal, seedFound = int(n), true
	}

	prev, prevOK := wineSpecFromReport(previous)
	contextCue := wineKeepConditionCue(lower) || studyExpHasAny(lower, []string{
		"上次实验", "继续实验", "接着实验",
	})
	requiresPrior := !direct || contextCue || (oldFound && !seedFound)
	if requiresPrior && !prevOK {
		return wineSkip("没有找到同一学习会话中可继承的上一次成功实验记录，不能默认沿用 k 或随机种子")
	}
	base := wineSpec{k: wineDefaultK, seed: wineDefaultSeed, trainPercent: wineTrainPercent}
	if prevOK {
		base = prev
	}
	explicitComplete := direct && kFound && seedFound
	if oldFound && prevOK && oldK != prev.k && !explicitComplete {
		return wineSkip(fmt.Sprintf("把 k 从 %d 改成 %d 与上次实验记录的 k=%d 冲突，未执行计算", oldK, k, prev.k))
	}
	if oldFound && !prevOK && !explicitComplete {
		return wineSkip("没有找到同一学习会话中可继承的上一次成功实验记录，不能按“从旧 k 改成新 k”的上下文执行")
	}
	if kFound {
		base.k = k
	}
	if seedFound {
		base.seed = seedVal
	}

	rows, err := wineParseRows(wineDataRaw)
	if err != nil {
		return wineSkip("内置 Wine 数据解析失败：" + err.Error())
	}
	out, err := wineRun(rows, base.k, base.seed)
	if err != nil {
		return wineSkip(err.Error())
	}
	return wineOKPrefix + out
}

func wineSkip(reason string) string {
	return fmt.Sprintf("%s：%s。未执行计算；目前仅支持本地内置 UCI Wine 数据、KNN（欧氏距离、多数投票、平票取标签较小者）、固定随机种子可复现 70%%/30%% 划分、训练集 z-score 标准化前后对比。", wineSkipPrefix, reason)
}

func wineParseRows(raw string) ([]wineRow, error) {
	var rows []wineRow
	for i, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 2 {
			return nil, fmt.Errorf("第 %d 行格式错误", i+1)
		}
		labelFloat, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		if err != nil {
			return nil, fmt.Errorf("第 %d 行标签无法解析", i+1)
		}
		label := int(labelFloat)
		if float64(label) != labelFloat || label < 1 || label > 3 {
			return nil, fmt.Errorf("第 %d 行标签超出 1/2/3 类别", i+1)
		}
		x := make([]float64, 0, len(parts)-1)
		for _, p := range parts[1:] {
			v, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
				return nil, fmt.Errorf("第 %d 行存在无法解析的特征值", i+1)
			}
			x = append(x, v)
		}
		if len(x) == 0 || (len(rows) > 0 && len(x) != len(rows[0].x)) {
			return nil, fmt.Errorf("第 %d 行特征数与前面不一致", i+1)
		}
		rows = append(rows, wineRow{label: label, x: x})
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("内置 Wine 数据为空")
	}
	return rows, nil
}

func wineRun(rows []wineRow, k, seed int) (string, error) {
	n, d := len(rows), len(rows[0].x)
	if n < 10 {
		return "", fmt.Errorf("内置 Wine 样本不足以划分训练集和测试集")
	}
	trainN := n * wineTrainPercent / 100
	testN := n - trainN
	if k > trainN {
		return "", fmt.Errorf("k=%d 超过训练样本数 %d，无法计算", k, trainN)
	}
	perm := rand.New(rand.NewSource(int64(seed))).Perm(n)
	trainIdx := append([]int(nil), perm[:trainN]...)
	testIdx := append([]int(nil), perm[trainN:]...)

	mean := make([]float64, d)
	std := make([]float64, d)
	for _, idx := range trainIdx {
		for j, v := range rows[idx].x {
			mean[j] += v
		}
	}
	for j := range mean {
		mean[j] /= float64(trainN)
	}
	for _, idx := range trainIdx {
		for j, v := range rows[idx].x {
			diff := v - mean[j]
			std[j] += diff * diff
		}
	}
	for j := range std {
		std[j] = math.Sqrt(std[j] / float64(trainN))
		if std[j] == 0 || math.IsNaN(std[j]) || math.IsInf(std[j], 0) {
			return "", fmt.Errorf("训练集第 %d 个特征标准差为零或无效，无法标准化", j+1)
		}
	}

	rawCorrect, stdCorrect := 0, 0
	for _, idx := range testIdx {
		if winePredict(rows, trainIdx, idx, k, nil, nil) == rows[idx].label {
			rawCorrect++
		}
		if winePredict(rows, trainIdx, idx, k, mean, std) == rows[idx].label {
			stdCorrect++
		}
	}
	rawPct := 100 * float64(rawCorrect) / float64(testN)
	stdPct := 100 * float64(stdCorrect) / float64(testN)
	diffCount := stdCorrect - rawCorrect
	diffPct := stdPct - rawPct
	trend := "持平"
	if diffCount > 0 {
		trend = fmt.Sprintf("提高 %d 个（%+.2f 个百分点）", diffCount, diffPct)
	} else if diffCount < 0 {
		trend = fmt.Sprintf("下降 %d 个（%+.2f 个百分点）", -diffCount, diffPct)
	}

	return fmt.Sprintf(
		"运行 Wine 数据集 KNN 标准化/准确率对比（本机进程内实际计算，不执行课件 Python 或外部代码，不联网）。\n"+
			"数据：内置 UCI Wine 原始数据，共 %d 个样本、%d 个特征、3 个类别（标签 1/2/3，第一列为标签，无缺失值）。\n"+
			"划分算法：以随机种子 %d 初始化 Fisher–Yates 洗牌（math/rand.Perm）后取前 %d 个为训练集（%d%%）、其余 %d 个为测试集（%d%%）；训练 %d 个，测试 %d 个；相同种子与参数可复现。\n"+
			"预处理：标准化组按训练集均值与总体标准差做 z-score，只用训练集拟合，测试集复用训练集统计量；未标准化组使用原始特征。\n"+
			"模型：KNN，k=%d，欧氏距离，多数投票；平票时取票数并列类别中标签较小者。\n"+
			"未标准化：正确 %d/%d = %.2f%%。\n"+
			"标准化后：正确 %d/%d = %.2f%%。\n"+
			"对比：标准化后准确率变化为%s。\n"+
			"限制：结果只对内置 Wine 数据、本次随机划分与上述参数成立；采用内置算法，未执行课件中的 Python。",
		n, d, seed, trainN, wineTrainPercent, testN, 100-wineTrainPercent, trainN, testN,
		k,
		rawCorrect, testN, rawPct,
		stdCorrect, testN, stdPct,
		trend,
	), nil
}

func winePredict(rows []wineRow, trainIdx []int, query int, k int, mean, std []float64) int {
	type neighbor struct {
		dist  float64
		index int
		label int
	}
	q := rows[query].x
	dists := make([]neighbor, len(trainIdx))
	for i, ti := range trainIdx {
		tx := rows[ti].x
		var sum float64
		for j := range q {
			qj, tj := q[j], tx[j]
			if mean != nil {
				qj = (qj - mean[j]) / std[j]
				tj = (tj - mean[j]) / std[j]
			}
			diff := qj - tj
			sum += diff * diff
		}
		dists[i] = neighbor{dist: math.Sqrt(sum), index: ti, label: rows[ti].label}
	}
	sort.Slice(dists, func(i, j int) bool {
		if dists[i].dist != dists[j].dist {
			return dists[i].dist < dists[j].dist
		}
		return dists[i].index < dists[j].index
	})
	votes := map[int]int{}
	for _, nb := range dists[:k] {
		votes[nb.label]++
	}
	bestLabel, bestVotes := 0, -1
	for label, count := range votes {
		if count > bestVotes || (count == bestVotes && label < bestLabel) {
			bestLabel, bestVotes = label, count
		}
	}
	return bestLabel
}
