// Package experiment 提供受限的教学代码解释器。
//
// 这里的 Evaluate 不是安全边界：它只负责限制单次 Starlark 脚本的输入长度、
// 执行步数与输出长度，并禁用模块加载等宿主能力。调用方必须把它放在隔离的
// 子进程里运行，并由操作系统限制内存、CPU、文件与网络。
package experiment

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"

	"go.starlark.net/resolve"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// 解释器限制。导出这些常量便于调用方与测试对齐同一套上限。
const (
	// MaxCodeBytes 是脚本源码的最大字节数。
	MaxCodeBytes = 16 * 1024
	// MaxSteps 是 Starlark 抽象执行步数上限。
	MaxSteps = 200_000
	// MaxOutputBytes 是所有 print 输出合计的最大字节数（含换行）。
	MaxOutputBytes      = 8 * 1024
	maxLiteralAbs       = 1_000_000
	maxPowerExponent    = 12
	maxRepeatFactor     = 10_000
	maxContainerLiteral = 10_000
)

// syntaxOptions 只开放教学需要的有界子集：
// 允许顶层 if/for 与全局变量重新赋值，不允许 while、set 与递归。
var syntaxOptions = &syntax.FileOptions{
	TopLevelControl: true,
	GlobalReassign:  true,
	Recursion:       false,
}

// Evaluate 在受限环境中执行 code，返回 print 产生的文本。
// 空代码返回空字符串和 nil 错误。返回的错误为面向学生/日志的中文描述，
// 不包含宿主路径或内部堆栈。
func Evaluate(code string) (string, error) {
	if len(code) > MaxCodeBytes {
		return "", fmt.Errorf("代码过长：最多 %d 字节，当前 %d 字节", MaxCodeBytes, len(code))
	}
	if strings.TrimSpace(code) == "" {
		return "", nil
	}

	file, err := syntaxOptions.Parse("lesson.star", code, 0)
	if err != nil {
		return "", formatSyntaxError(err)
	}
	if err := checkCost(file); err != nil {
		return "", err
	}

	var out strings.Builder
	outputLimited := false
	stepsLimited := false
	budget := &stepBudget{}

	var thread *starlark.Thread
	thread = &starlark.Thread{
		Name: "aporis-lesson",
		Print: func(_ *starlark.Thread, msg string) {
			if out.Len()+len(msg)+1 > MaxOutputBytes {
				outputLimited = true
				thread.Cancel("输出超过限制")
				return
			}
			out.WriteString(msg)
			out.WriteByte('\n')
		},
		Load: func(_ *starlark.Thread, module string) (starlark.StringDict, error) {
			return nil, fmt.Errorf("不支持导入模块 %q", module)
		},
		OnMaxSteps: func(th *starlark.Thread) {
			stepsLimited = true
			th.Cancel("超过执行步数上限")
		},
	}
	thread.SetMaxExecutionSteps(MaxSteps)
	thread.SetLocal(stepBudgetLocalKey, budget)

	if _, err := starlark.ExecFileOptions(syntaxOptions, thread, "lesson.star", code, predeclared()); err != nil {
		switch {
		case outputLimited:
			return strings.TrimRight(out.String(), "\n"), fmt.Errorf("输出过长：最多 %d 字节，请减少 print 内容", MaxOutputBytes)
		case stepsLimited || budget.exhausted:
			return strings.TrimRight(out.String(), "\n"), fmt.Errorf("执行超过步数上限（%d 步），请减少循环次数或数据量", MaxSteps)
		default:
			return "", formatEvalError(err)
		}
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

func translateStarlarkMessage(msg string) string {
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "does not support while loops") {
		return "不支持 while 循环，请改用有限次数的 for 循环（例如 for i in range(...)）"
	}
	if strings.Contains(lower, "called recursively") {
		return "不支持递归调用函数，请改用有限次数的 for 循环"
	}
	return msg
}

func formatSyntaxError(err error) error {
	var se syntax.Error
	if errors.As(err, &se) {
		msg := translateStarlarkMessage(se.Msg)
		if se.Pos.Line > 0 {
			return fmt.Errorf("语法错误（第 %d 行第 %d 列）：%s", se.Pos.Line, se.Pos.Col, msg)
		}
		return fmt.Errorf("语法错误：%s", msg)
	}
	var sep *syntax.Error
	if errors.As(err, &sep) && sep != nil {
		msg := translateStarlarkMessage(sep.Msg)
		if sep.Pos.Line > 0 {
			return fmt.Errorf("语法错误（第 %d 行第 %d 列）：%s", sep.Pos.Line, sep.Pos.Col, msg)
		}
		return fmt.Errorf("语法错误：%s", msg)
	}
	return fmt.Errorf("语法错误：%s", translateStarlarkMessage(err.Error()))
}

func formatEvalError(err error) error {
	var rel resolve.ErrorList
	if errors.As(err, &rel) && len(rel) > 0 {
		first := rel[0]
		msg := translateStarlarkMessage(first.Msg)
		if first.Pos.Line > 0 {
			return fmt.Errorf("语法限制（第 %d 行第 %d 列）：%s", first.Pos.Line, first.Pos.Col, msg)
		}
		return fmt.Errorf("语法限制：%s", msg)
	}
	var re resolve.Error
	if errors.As(err, &re) {
		msg := translateStarlarkMessage(re.Msg)
		if re.Pos.Line > 0 {
			return fmt.Errorf("语法限制（第 %d 行第 %d 列）：%s", re.Pos.Line, re.Pos.Col, msg)
		}
		return fmt.Errorf("语法限制：%s", msg)
	}
	var ee *starlark.EvalError
	if errors.As(err, &ee) {
		msg := translateStarlarkMessage(ee.Msg)
		if n := len(ee.CallStack); n > 0 {
			line := ee.CallStack[n-1].Pos.Line
			if line > 0 {
				return fmt.Errorf("运行错误（第 %d 行）：%s", line, msg)
			}
		}
		return fmt.Errorf("运行错误：%s", msg)
	}
	msg := translateStarlarkMessage(err.Error())
	if msg != err.Error() {
		return fmt.Errorf("语法限制：%s", msg)
	}
	return fmt.Errorf("运行错误：%v", err)
}

// checkCost 在执行前拒绝明显会一次性分配大量内存或消耗大量 CPU 的表达式。
// 循环与动态规模仍由 MaxSteps 与 MaxOutputBytes 兜底。
func checkCost(file *syntax.File) error {
	var violation error
	syntax.Walk(file, func(n syntax.Node) bool {
		if violation != nil {
			return false
		}
		switch node := n.(type) {
		case *syntax.Literal:
			if err := checkLiteral(node); err != nil {
				violation = err
			}
		case *syntax.BinaryExpr:
			if err := checkBinary(node); err != nil {
				violation = err
			}
		case *syntax.ListExpr:
			if len(node.List) > maxContainerLiteral {
				violation = fmt.Errorf("第 %d 行：列表字面量元素过多（最多 %d 个）", node.Lbrack.Line, maxContainerLiteral)
			}
		case *syntax.TupleExpr:
			if len(node.List) > maxContainerLiteral {
				pos, _ := node.Span()
				violation = fmt.Errorf("第 %d 行：元组字面量元素过多（最多 %d 个）", pos.Line, maxContainerLiteral)
			}
		case *syntax.DictExpr:
			if len(node.List) > maxContainerLiteral {
				violation = fmt.Errorf("第 %d 行：字典字面量元素过多（最多 %d 个）", node.Lbrace.Line, maxContainerLiteral)
			}
		}
		return violation == nil
	})
	return violation
}

func checkLiteral(lit *syntax.Literal) error {
	switch v := lit.Value.(type) {
	case int64:
		if v > maxLiteralAbs || v < -maxLiteralAbs {
			return fmt.Errorf("第 %d 行：整数常量过大（绝对值最多 %d）", lit.TokenPos.Line, maxLiteralAbs)
		}
	case *big.Int:
		if v != nil && v.BitLen() > 20 {
			return fmt.Errorf("第 %d 行：整数常量过大（绝对值最多 %d）", lit.TokenPos.Line, maxLiteralAbs)
		}
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Abs(v) > float64(maxLiteralAbs) {
			return fmt.Errorf("第 %d 行：浮点常量超出允许范围（绝对值最多 %d）", lit.TokenPos.Line, maxLiteralAbs)
		}
	}
	return nil
}

func checkBinary(b *syntax.BinaryExpr) error {
	switch b.Op {
	case syntax.STARSTAR:
		lit, ok := b.Y.(*syntax.Literal)
		if !ok {
			return fmt.Errorf("第 %d 行：幂运算的指数必须是 0 到 %d 的整数常量", b.OpPos.Line, maxPowerExponent)
		}
		exp, ok := lit.Value.(int64)
		if !ok || exp < 0 || exp > maxPowerExponent {
			return fmt.Errorf("第 %d 行：幂运算的指数必须是 0 到 %d 的整数常量", b.OpPos.Line, maxPowerExponent)
		}
	case syntax.STAR:
		// 拦截 [..] * N、'x' * N 这类常量重复构造。
		if isContainerLike(b.X) || isContainerLike(b.Y) {
			if lit, ok := b.Y.(*syntax.Literal); ok {
				if n, ok := lit.Value.(int64); ok && (n > maxRepeatFactor || n < -maxRepeatFactor) {
					return fmt.Errorf("第 %d 行：重复次数过大（最多 %d）", b.OpPos.Line, maxRepeatFactor)
				}
			}
			if lit, ok := b.X.(*syntax.Literal); ok {
				if n, ok := lit.Value.(int64); ok && (n > maxRepeatFactor || n < -maxRepeatFactor) {
					return fmt.Errorf("第 %d 行：重复次数过大（最多 %d）", b.OpPos.Line, maxRepeatFactor)
				}
			}
		}
	}
	return nil
}

func isContainerLike(e syntax.Expr) bool {
	switch x := e.(type) {
	case *syntax.ListExpr, *syntax.TupleExpr, *syntax.Comprehension:
		return true
	case *syntax.Literal:
		return x.Token == syntax.STRING || x.Token == syntax.BYTES
	}
	return false
}

const stepBudgetLocalKey = "aporis.stepBudget"

var errStepBudgetExceeded = errors.New("超过执行步数上限")

// stepBudget 记录内置函数逐项消耗的工作量，和解释器自身的步数一起计入
// MaxSteps，避免 sum/mean 在单次内置调用里绕过步数限制。
type stepBudget struct {
	charged   uint64
	exhausted bool
}

func (b *stepBudget) charge(thread *starlark.Thread) error {
	if b == nil {
		return nil
	}
	b.charged++
	if thread.ExecutionSteps()+b.charged > MaxSteps {
		b.exhausted = true
		if thread != nil {
			thread.Cancel("超过执行步数上限")
		}
		return errStepBudgetExceeded
	}
	return nil
}

func chargeStep(thread *starlark.Thread) error {
	if thread == nil {
		return nil
	}
	b, _ := thread.Local(stepBudgetLocalKey).(*stepBudget)
	return b.charge(thread)
}

// predeclared 返回除 Starlark 安全内置函数（print、len、range、sorted 等）之外
// 额外提供的教学辅助函数。不提供任何文件、网络、模块、eval 或 shell 能力。
func predeclared() starlark.StringDict {
	return starlark.StringDict{
		"abs":  starlark.NewBuiltin("abs", builtinAbs),
		"sum":  starlark.NewBuiltin("sum", builtinSum),
		"sqrt": starlark.NewBuiltin("sqrt", builtinSqrt),
		"mean": starlark.NewBuiltin("mean", builtinMean),
	}
}

func builtinAbs(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x starlark.Value
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "x", &x); err != nil {
		return nil, err
	}
	switch v := x.(type) {
	case starlark.Int:
		if v.Sign() < 0 {
			neg, err := v.Unary(syntax.MINUS)
			if err != nil {
				return nil, err
			}
			return neg, nil
		}
		return v, nil
	case starlark.Float:
		return starlark.Float(math.Abs(float64(v))), nil
	default:
		return nil, fmt.Errorf("abs: 需要 int 或 float，得到 %s", x.Type())
	}
}

func builtinSum(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var iterable starlark.Value
	var start starlark.Value = starlark.MakeInt(0)
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "iterable", &iterable, "start?", &start); err != nil {
		return nil, err
	}
	acc, err := newNumberAccumulator(start)
	if err != nil {
		return nil, fmt.Errorf("sum: start %w", err)
	}
	it := starlark.Iterate(iterable)
	if it == nil {
		return nil, fmt.Errorf("sum: 需要可迭代对象，得到 %s", iterable.Type())
	}
	defer it.Done()
	var item starlark.Value
	for it.Next(&item) {
		if err := chargeStep(thread); err != nil {
			return nil, err
		}
		if err := acc.add(item); err != nil {
			return nil, fmt.Errorf("sum: %w", err)
		}
	}
	return acc.value(), nil
}

func builtinSqrt(_ *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x starlark.Value
	if err := starlark.UnpackArgs(b.Name(), args, kwargs, "x", &x); err != nil {
		return nil, err
	}
	f, err := toFloat(x)
	if err != nil {
		return nil, fmt.Errorf("sqrt: %w", err)
	}
	if f < 0 {
		return nil, fmt.Errorf("sqrt: 不能对负数开平方")
	}
	return starlark.Float(math.Sqrt(f)), nil
}

func builtinMean(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(kwargs) > 0 {
		return nil, fmt.Errorf("mean: 不接受关键字参数")
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("mean: 至少需要一个数值")
	}
	// mean([1, 2, 3])、mean(1, 2, 3) 与 mean(range(...)) 都支持；
	// 单次迭代累计，逐项计入步数预算，不把输入复制成大数组。
	var sum float64
	var count int
	add := func(v starlark.Value) error {
		if err := chargeStep(thread); err != nil {
			return err
		}
		f, err := toFloat(v)
		if err != nil {
			return fmt.Errorf("mean: %w", err)
		}
		sum += f
		count++
		return nil
	}
	if len(args) == 1 {
		if it := starlark.Iterate(args[0]); it != nil {
			defer it.Done()
			var v starlark.Value
			for it.Next(&v) {
				if err := add(v); err != nil {
					return nil, err
				}
			}
		} else if err := add(args[0]); err != nil {
			return nil, err
		}
	} else {
		for _, v := range args {
			if err := add(v); err != nil {
				return nil, err
			}
		}
	}
	if count == 0 {
		return nil, fmt.Errorf("mean: 序列为空")
	}
	return starlark.Float(sum / float64(count)), nil
}

func toFloat(x starlark.Value) (float64, error) {
	switch v := x.(type) {
	case starlark.Int:
		f, _ := new(big.Float).SetInt(v.BigInt()).Float64()
		if math.IsInf(f, 0) {
			return 0, fmt.Errorf("数值超出浮点范围")
		}
		return f, nil
	case starlark.Float:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, fmt.Errorf("数值不是有限值")
		}
		return f, nil
	default:
		return 0, fmt.Errorf("需要 int 或 float，得到 %s", x.Type())
	}
}

// numberAccumulator 在 int 与 float 混合时保持可预测的结果类型：
// 只要出现过 float，结果就是 float。
type numberAccumulator struct {
	hasInt   bool
	intSum   *big.Int
	floatSum float64
	hasFloat bool
}

func newNumberAccumulator(start starlark.Value) (*numberAccumulator, error) {
	acc := &numberAccumulator{intSum: new(big.Int)}
	switch v := start.(type) {
	case starlark.Int:
		acc.hasInt = true
		acc.intSum.Set(v.BigInt())
	case starlark.Float:
		acc.addFloat(float64(v))
	default:
		return nil, fmt.Errorf("需要 int 或 float，得到 %s", start.Type())
	}
	return acc, nil
}

func (a *numberAccumulator) add(x starlark.Value) error {
	switch v := x.(type) {
	case starlark.Int:
		if a.hasFloat {
			f, err := toFloat(v)
			if err != nil {
				return err
			}
			a.addFloat(f)
		} else {
			a.hasInt = true
			a.intSum.Add(a.intSum, v.BigInt())
		}
	case starlark.Float:
		f := float64(v)
		if !a.hasFloat && a.hasInt {
			a.floatSum, _ = new(big.Float).SetInt(a.intSum).Float64()
		}
		a.addFloat(f)
	default:
		return fmt.Errorf("需要 int 或 float，得到 %s", x.Type())
	}
	return nil
}

func (a *numberAccumulator) addFloat(f float64) {
	a.hasFloat = true
	a.floatSum += f
}

func (a *numberAccumulator) value() starlark.Value {
	if a.hasFloat {
		return starlark.Float(a.floatSum)
	}
	return starlark.MakeBigInt(a.intSum)
}
