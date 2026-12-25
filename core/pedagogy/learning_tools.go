package pedagogy

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// M4 本地学习工具：只在学生明确要求验算/计算数学算式、两点欧式距离或
// 一组数据的统计量时触发。全部计算在进程内完成，不执行代码、命令、
// 文件或网络操作；无法明确解析时返回空串，不猜测数字。

const (
	learningToolMaxExprLen  = 256
	learningToolMaxDataNums = 64
	learningToolMaxDepth    = 32
)

var learningToolNumberRe = regexp.MustCompile(`[-+]?(?:\d+(?:\.\d+)?|\.\d+)`)

type learningToolFailure struct {
	Input  string
	Reason string
}

// LearningToolEvidence 检查学生问题，命中明确可核验的本地数学工具时返回
// 便于导师引用的中文已验证事实（带输入、输出与限制）；不命中或无法明确
// 解析时返回空串。
func LearningToolEvidence(question string) string {
	q := strings.TrimSpace(question)
	if q == "" {
		return ""
	}
	if ev, ok := learningToolDistance(q); ok {
		return ev
	}
	if ev, ok := learningToolStats(q); ok {
		return ev
	}
	if ev, ok := learningToolArithmetic(q); ok {
		return ev
	}
	return ""
}

// ---------- 算术计算 ----------

var learningToolCalcTriggers = []string{"验算", "计算", "算一算", "求值"}

func learningToolArithmetic(q string) (string, bool) {
	pos, trigger := -1, ""
	for _, t := range learningToolCalcTriggers {
		if i := strings.Index(q, t); i >= 0 && (pos < 0 || i < pos) {
			pos, trigger = i, t
		}
	}
	if pos < 0 {
		return "", false
	}
	rest := strings.TrimSpace(q[pos+len(trigger):])
	// 明确要求验算/计算后若还带有“这个方程/公式”等非纯算式内容则不触发。
	rest = trimLearningToolEdges(rest)
	if rest == "" || len([]rune(rest)) > learningToolMaxExprLen {
		if rest != "" {
			return learningToolLimit("超过容量限制（算式最多 %d 字符）", rest), true
		}
		return "", false
	}
	expr, ok := normalizeLearningToolExpr(rest)
	if !ok {
		return "", false
	}
	val, err := evalLearningToolExpr(expr)
	if err != nil {
		if err == errLearningToolDivZero {
			return learningToolFailureText(rest, "除数为零，无法验算"), true
		}
		if err == errLearningToolLimit {
			return learningToolFailureText(rest, "算式嵌套或数值超出本工具容量限制"), true
		}
		return "", false
	}
	return fmt.Sprintf("已本地验算：输入 %s；输出 = %s。%s", rest, formatLearningToolNum(val), learningToolLimitNote()), true
}

var learningToolEdgeSuffixes = []string{
	"等于多少", "等于几", "是多少", "的结果", "的结果是", "结果", "的值", "=?", "=？",
	"?", "？", "。", "！", "!", "，", ",", ";", "；",
}

var learningToolEdgePrefixes = []string{"一下", "下", "：", ":", " "}

func trimLearningToolEdges(s string) string {
	s = strings.TrimSpace(s)
	changed := true
	for changed {
		changed = false
		for _, p := range learningToolEdgePrefixes {
			if strings.HasPrefix(s, p) {
				s = strings.TrimSpace(strings.TrimPrefix(s, p))
				changed = true
			}
		}
		for _, suf := range learningToolEdgeSuffixes {
			if strings.HasSuffix(s, suf) {
				s = strings.TrimSpace(strings.TrimSuffix(s, suf))
				changed = true
			}
		}
	}
	return s
}

func normalizeLearningToolExpr(s string) (string, bool) {
	var b strings.Builder
	hasDigit, hasOp := false, false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
			b.WriteRune(r)
		case r == '.':
			b.WriteRune(r)
		case r == '+' || r == '-' || r == '*' || r == '/' || r == '^' || r == '(' || r == ')':
			if r == '+' || r == '-' || r == '*' || r == '/' || r == '^' {
				hasOp = true
			}
			b.WriteRune(r)
		case r == '×' || r == '·':
			hasOp = true
			b.WriteRune('*')
		case r == '÷':
			hasOp = true
			b.WriteRune('/')
		case r == '（':
			b.WriteRune('(')
		case r == '）':
			b.WriteRune(')')
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			// 忽略空白
		default:
			return "", false
		}
	}
	if !hasDigit || !hasOp {
		return "", false
	}
	return b.String(), true
}

var (
	errLearningToolDivZero = fmt.Errorf("division by zero")
	errLearningToolLimit   = fmt.Errorf("limit exceeded")
	errLearningToolSyntax  = fmt.Errorf("invalid expression")
)

type learningToolParser struct {
	src   string
	pos   int
	depth int
}

func evalLearningToolExpr(src string) (float64, error) {
	p := &learningToolParser{src: src}
	v, err := p.parseExpr()
	if err != nil {
		return 0, err
	}
	p.skipSpace()
	if p.pos != len(p.src) {
		return 0, errLearningToolSyntax
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errLearningToolLimit
	}
	return v, nil
}

func (p *learningToolParser) skipSpace() {
	for p.pos < len(p.src) && (p.src[p.pos] == ' ' || p.src[p.pos] == '\t' || p.src[p.pos] == '\n' || p.src[p.pos] == '\r') {
		p.pos++
	}
}

func (p *learningToolParser) peek() byte {
	p.skipSpace()
	if p.pos >= len(p.src) {
		return 0
	}
	return p.src[p.pos]
}

func (p *learningToolParser) parseExpr() (float64, error) {
	left, err := p.parseTerm()
	if err != nil {
		return 0, err
	}
	for {
		op := p.peek()
		if op != '+' && op != '-' {
			return left, nil
		}
		p.pos++
		right, err := p.parseTerm()
		if err != nil {
			return 0, err
		}
		if op == '+' {
			left += right
		} else {
			left -= right
		}
		if math.IsNaN(left) || math.IsInf(left, 0) {
			return 0, errLearningToolLimit
		}
	}
}

func (p *learningToolParser) parseTerm() (float64, error) {
	left, err := p.parseUnary()
	if err != nil {
		return 0, err
	}
	for {
		op := p.peek()
		if op != '*' && op != '/' {
			return left, nil
		}
		p.pos++
		right, err := p.parseUnary()
		if err != nil {
			return 0, err
		}
		if op == '*' {
			left *= right
		} else {
			if right == 0 {
				return 0, errLearningToolDivZero
			}
			left /= right
		}
		if math.IsNaN(left) || math.IsInf(left, 0) {
			return 0, errLearningToolLimit
		}
	}
}

func (p *learningToolParser) parseUnary() (float64, error) {
	op := p.peek()
	if op == '+' || op == '-' {
		p.pos++
		v, err := p.parseUnary()
		if err != nil {
			return 0, err
		}
		if op == '-' {
			return -v, nil
		}
		return v, nil
	}
	return p.parsePower()
}

func (p *learningToolParser) parsePower() (float64, error) {
	base, err := p.parsePrimary()
	if err != nil {
		return 0, err
	}
	if p.peek() != '^' {
		return base, nil
	}
	p.pos++
	exp, err := p.parseUnary()
	if err != nil {
		return 0, err
	}
	// 限制指数规模，避免无意义的大数运算。
	if math.Abs(exp) > 1024 {
		return 0, errLearningToolLimit
	}
	v := math.Pow(base, exp)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errLearningToolLimit
	}
	return v, nil
}

func (p *learningToolParser) parsePrimary() (float64, error) {
	p.skipSpace()
	if p.pos >= len(p.src) {
		return 0, errLearningToolSyntax
	}
	if p.src[p.pos] == '(' {
		p.depth++
		if p.depth > learningToolMaxDepth {
			return 0, errLearningToolLimit
		}
		p.pos++
		v, err := p.parseExpr()
		if err != nil {
			return 0, err
		}
		if p.peek() != ')' {
			return 0, errLearningToolSyntax
		}
		p.pos++
		p.depth--
		return v, nil
	}
	start := p.pos
	seenDot, seenDigit := false, false
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if c >= '0' && c <= '9' {
			seenDigit = true
			p.pos++
			continue
		}
		if c == '.' && !seenDot {
			seenDot = true
			p.pos++
			continue
		}
		break
	}
	if !seenDigit {
		return 0, errLearningToolSyntax
	}
	v, err := strconv.ParseFloat(p.src[start:p.pos], 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errLearningToolSyntax
	}
	return v, nil
}

// ---------- 两点欧式距离 ----------

var learningToolDistanceKeywords = []string{"欧氏距离", "欧几里得距离", "欧式距离", "距离"}

// 明确要求其它距离度量时不做欧氏距离计算，含混提及时也留空。
var learningToolNonEuclidKeywords = []string{
	"曼哈顿", "出租车距离", "城市街区", "切比雪夫", "闵可夫斯基", "马氏距离", "余弦距离", "汉明距离",
}

type learningToolPoint struct {
	X, Y float64
}

func learningToolDistance(q string) (string, bool) {
	hasKeyword := false
	for _, k := range learningToolDistanceKeywords {
		if strings.Contains(q, k) {
			hasKeyword = true
			break
		}
	}
	if !hasKeyword {
		return "", false
	}
	for _, k := range learningToolNonEuclidKeywords {
		if strings.Contains(q, k) {
			return "", false
		}
	}
	points, ok := learningToolExtractPoints(q)
	if !ok || len(points) != 2 {
		return "", false
	}
	dx := points[0].X - points[1].X
	dy := points[0].Y - points[1].Y
	d := math.Hypot(dx, dy)
	input := fmt.Sprintf("(%s, %s) 与 (%s, %s)",
		formatLearningToolNum(points[0].X), formatLearningToolNum(points[0].Y),
		formatLearningToolNum(points[1].X), formatLearningToolNum(points[1].Y))
	return fmt.Sprintf("已本地计算欧氏距离：输入 %s；输出 d = %s。仅支持两点平面坐标，不执行代码或访问外部。", input, formatLearningToolNum(d)), true
}

func learningToolExtractPoints(q string) ([]learningToolPoint, bool) {
	q = strings.NewReplacer("（", "(", "）", ")").Replace(q)
	var pts []learningToolPoint
	for i := 0; i < len(q); i++ {
		if q[i] != '(' {
			continue
		}
		j := i + 1
		for j < len(q) && q[j] != ')' {
			j++
		}
		if j >= len(q) {
			break
		}
		inner := q[i+1 : j]
		if strings.ContainsAny(inner, "()") {
			i = j
			continue
		}
		nums := learningToolNumberRe.FindAllString(inner, -1)
		if len(nums) != 2 {
			i = j
			continue
		}
		// 括号内除两个数字与常见分隔符外不应有别的非数学内容。
		if !learningToolOnlyPointChars(inner, nums) {
			i = j
			continue
		}
		x, err1 := strconv.ParseFloat(nums[0], 64)
		y, err2 := strconv.ParseFloat(nums[1], 64)
		if err1 != nil || err2 != nil {
			i = j
			continue
		}
		pts = append(pts, learningToolPoint{X: x, Y: y})
		i = j
		if len(pts) > 8 {
			return nil, false
		}
	}
	if len(pts) != 2 {
		return nil, false
	}
	return pts, true
}

func learningToolOnlyPointChars(inner string, nums []string) bool {
	rest := inner
	for _, n := range nums {
		rest = strings.Replace(rest, n, "", 1)
	}
	for _, r := range rest {
		if !unicode.IsSpace(r) && r != ',' && r != '，' && r != ';' && r != '；' && r != '、' {
			return false
		}
	}
	return true
}

// ---------- 数据统计 ----------

var (
	learningToolMeanKeys  = []string{"均值", "平均数", "平均值", "mean"}
	learningToolVarKeys   = []string{"方差"}
	learningToolStdKeys   = []string{"标准差"}
	learningToolZKeys     = []string{"z分数", "z 分数", "z-score", "zscore", "标准分数"}
	learningToolDataSepRe = regexp.MustCompile(`^[\s,，、;；]+$`)
	learningToolDataRunRe = regexp.MustCompile(`[-+]?(?:\d+(?:\.\d+)?|\.\d+)(?:(?:\s*[,，、;；]\s*|\s+)[-+]?(?:\d+(?:\.\d+)?|\.\d+))+`)
)

// learningToolExtractData 只接受方括号内明确的数据，或问题中唯一一段
// 由分隔符连续连接的数字序列；其它位置出现的“3 个点”“第 16 页”“K=3”
// 等数字不参与统计，存在多段候选数据时返回空。
func learningToolExtractData(q string) ([]float64, bool) {
	var brackets []string
	for i := 0; i < len(q); i++ {
		if q[i] != '[' {
			continue
		}
		j := strings.IndexByte(q[i+1:], ']')
		if j < 0 {
			return nil, false
		}
		brackets = append(brackets, q[i+1:i+1+j])
		i += j + 1
	}
	if len(brackets) > 0 {
		if len(brackets) != 1 {
			return nil, false
		}
		return learningToolParseDataList(brackets[0])
	}
	var runs [][]float64
	for _, loc := range learningToolDataRunRe.FindAllStringIndex(q, -1) {
		start, end := loc[0], loc[1]
		if start > 0 && learningToolDataAdjacent(q[start-1]) {
			continue
		}
		if end < len(q) && learningToolDataAdjacent(q[end]) {
			continue
		}
		values, ok := learningToolParseDataList(q[start:end])
		if !ok {
			continue
		}
		runs = append(runs, values)
	}
	if len(runs) != 1 {
		return nil, false
	}
	return runs[0], true
}

func learningToolDataAdjacent(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '.' || c == '_' || c == '='
}

func learningToolParseDataList(s string) ([]float64, bool) {
	locs := learningToolNumberRe.FindAllStringIndex(s, -1)
	if len(locs) < 2 {
		return nil, false
	}
	prevEnd := 0
	values := make([]float64, 0, len(locs))
	for i, loc := range locs {
		if i > 0 || prevEnd < loc[0] {
			if !learningToolDataSepRe.MatchString(s[prevEnd:loc[0]]) {
				return nil, false
			}
		}
		v, err := strconv.ParseFloat(s[loc[0]:loc[1]], 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, false
		}
		values = append(values, v)
		prevEnd = loc[1]
	}
	if prevEnd < len(s) && !learningToolDataSepRe.MatchString(s[prevEnd:]) {
		return nil, false
	}
	return values, true
}

func learningToolStats(q string) (string, bool) {
	lower := strings.ToLower(q)
	wantMean := containsAnyKey(lower, learningToolMeanKeys)
	wantVar := containsAnyKey(lower, learningToolVarKeys)
	wantStd := containsAnyKey(lower, learningToolStdKeys)
	wantZ := containsAnyKey(lower, learningToolZKeys)
	if !wantMean && !wantVar && !wantStd && !wantZ {
		return "", false
	}
	values, ok := learningToolExtractData(q)
	if !ok {
		return "", false
	}
	if len(values) > learningToolMaxDataNums {
		return fmt.Sprintf("本地统计未完成：输入含 %d 个数值，超过容量限制（最多 %d 个）。仅支持本地计算，不执行代码或访问外部。", len(values), learningToolMaxDataNums), true
	}
	n := float64(len(values))
	var sum float64
	for _, v := range values {
		sum += v
	}
	mean := sum / n
	var sq float64
	for _, v := range values {
		d := v - mean
		sq += d * d
	}
	variance := sq / n // 总体方差
	std := math.Sqrt(variance)
	if wantVar {
		wantMean = true
	}
	if wantStd {
		wantMean = true
	}
	if wantZ {
		wantMean = true
	}

	input := formatLearningToolList(values)
	var b strings.Builder
	fmt.Fprintf(&b, "已本地统计（%d 个数据）：输入 [%s]；输出 ", len(values), input)
	parts := []string{}
	if wantMean {
		parts = append(parts, "均值 = "+formatLearningToolNum(mean))
	}
	if wantVar {
		parts = append(parts, "总体方差 = "+formatLearningToolNum(variance))
	}
	if wantStd {
		parts = append(parts, "总体标准差 = "+formatLearningToolNum(std))
	}
	if wantZ {
		if std == 0 {
			parts = append(parts, "总体标准差为 0，Z分数无定义")
		} else {
			zs := make([]string, len(values))
			for i, v := range values {
				zs[i] = formatLearningToolNum((v - mean) / std)
			}
			parts = append(parts, "Z分数 = ["+strings.Join(zs, ", ")+"]")
		}
	}
	b.WriteString(strings.Join(parts, "；"))
	b.WriteString("。仅支持总体统计量，不执行代码或访问外部。")
	return b.String(), true
}

func containsAnyKey(s string, keys []string) bool {
	for _, k := range keys {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

// ---------- 输出与格式 ----------

func learningToolLimit(format string, input string) string {
	return fmt.Sprintf("本地工具未完成：输入 %s；原因：%s。%s", input, fmt.Sprintf(format, learningToolMaxExprLen), learningToolLimitNote())
}

func learningToolFailureText(input, reason string) string {
	return fmt.Sprintf("本地工具未完成：输入 %s；原因：%s。%s", input, reason, learningToolLimitNote())
}

func learningToolLimitNote() string {
	return "仅支持本地四则运算、括号、乘方、两点距离和总体统计，不执行代码、命令、文件或网络。"
}

func formatLearningToolNum(v float64) string {
	if math.Abs(v) < 1e-12 {
		v = 0
	}
	// 控制浮点尾差，保留最多 10 位有效小数。
	rounded := math.Round(v*1e10) / 1e10
	if math.Abs(rounded) < 1e-10 {
		rounded = 0
	}
	return strconv.FormatFloat(rounded, 'f', -1, 64)
}

func formatLearningToolList(values []float64) string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = formatLearningToolNum(v)
	}
	return strings.Join(out, ", ")
}
