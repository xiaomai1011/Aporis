package pedagogy

import (
	"strings"
	"testing"
)

func TestWineExperimentRunsAndReproduces(t *testing.T) {
	queries := []string{
		"帮我跑一下 Wine 数据集的 KNN 标准化准确率对比实验",
		"请用内置红酒数据实际运行一次 KNN 标准化前后准确率对比",
	}
	for _, q := range queries {
		got := WineExperiment(q)
		if !strings.HasPrefix(got, "已本地") {
			t.Fatalf("WineExperiment(%q) = %q, want 已本地 prefix", q, got)
		}
		for _, want := range []string{
			"178 个样本、13 个特征、3 个类别",
			"随机种子 42",
			"训练 124 个，测试 54 个",
			"只用训练集拟合，测试集复用训练集统计量",
			"k=4，欧氏距离，多数投票；平票时取票数并列类别中标签较小者",
			"未标准化：正确 41/54 = 75.93%",
			"标准化后：正确 52/54 = 96.30%",
			"提高 11 个（+20.37 个百分点）",
			"未执行课件中的 Python",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("WineExperiment(%q) missing %q:\n%s", q, want, got)
			}
		}
		if again := WineExperiment(q); again != got {
			t.Errorf("WineExperiment(%q) not reproducible", q)
		}
	}

	got := WineExperiment("用随机种子 7、k=5 跑 Wine 红酒数据集 KNN 标准化前后准确率对比")
	for _, want := range []string{
		"已本地", "随机种子 7", "k=5",
		"未标准化：正确 35/54 = 64.81%",
		"标准化后：正确 53/54 = 98.15%",
		"提高 18 个（+33.33 个百分点）",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("explicit k/seed result missing %q:\n%s", want, got)
		}
	}
	otherSeed := WineExperiment("用随机种子 8 跑 Wine 数据集 KNN 标准化准确率对比")
	if otherSeed == got || !strings.Contains(otherSeed, "随机种子 8") || !strings.Contains(otherSeed, "k=4") {
		t.Errorf("seed 8 result should differ and use default k=4: %q", otherSeed)
	}
}

func TestWineExperimentTieRuleAndData(t *testing.T) {
	rows, err := wineParseRows(wineDataRaw)
	if err != nil {
		t.Fatalf("wineParseRows: %v", err)
	}
	if len(rows) != 178 || len(rows[0].x) != 13 {
		t.Fatalf("rows=%d features=%d, want 178/13", len(rows), len(rows[0].x))
	}
	// 查询点在原点，两个训练点距离相同，票数 1:1 时取标签较小者。
	tieRows := []wineRow{{label: 2, x: []float64{-1}}, {label: 1, x: []float64{1}}, {label: 0, x: []float64{0}}}
	if got := winePredict(tieRows, []int{0, 1}, 2, 2, nil, nil); got != 1 {
		t.Fatalf("tie vote predicted %d, want smaller label 1", got)
	}
	// 标准化只用传入统计量：训练点 (4)->z=1，查询点 (2)->z=0，距离最近者标签为 3。
	stdRows := []wineRow{{label: 3, x: []float64{4}}, {label: 0, x: []float64{2}}}
	if got := winePredict(stdRows, []int{0}, 1, 1, []float64{2}, []float64{2}); got != 3 {
		t.Fatalf("standardized prediction = %d, want 3", got)
	}
}

func TestWineExperimentNotTriggeredForTeachingNegationOrTitles(t *testing.T) {
	for _, q := range []string{
		"",
		"讲讲 Wine 数据集的 KNN 标准化原理",
		"解释一下红酒数据 KNN 标准化前后准确率为什么不同",
		"不要跑 Wine 数据集 KNN 标准化准确率对比实验",
		"别帮我做 Wine KNN 标准化实验",
		"题目：Wine 数据集 KNN 标准化准确率对比实验",
		"作业：设计 Wine 数据集 KNN 标准化准确率对比实验",
		"Wine 数据集 KNN 标准化准确率对比结果是多少？",
		"帮我讲解 Wine 数据集 KNN 标准化对比实验",
		"跑一下 Iris 数据集的 KNN 标准化实验",
		"最近邻算法和标准化是什么",
	} {
		if got := WineExperiment(q); got != "" {
			t.Errorf("WineExperiment(%q) = %q, want empty (not applicable)", q, got)
		}
	}
}

func TestWineExperimentRefusesUnsupportedConditions(t *testing.T) {
	cases := []struct {
		q    string
		want string
	}{
		{"帮我用 Python 跑 Wine 数据集 KNN 标准化对比实验", "不执行课件 Python"},
		{"运行课件里的 Wine KNN 标准化准确率对比实验", "不执行课件 Python"},
		{"运行 Wine KNN 标准化实验代码", "不执行课件 Python"},
		{"用我自己的数据跑 Wine KNN 标准化准确率对比", "不读取外部或自定义数据"},
		{"帮我跑 Wine 数据集 KNN 曼哈顿距离标准化对比实验", "仅支持欧氏距离"},
		{"帮我跑 Wine 数据集 KNN 标准化 5 折交叉验证实验", "不做交叉验证"},
		{"帮我跑 Wine 数据集 KNN 标准化实验，k=0", "1~30"},
		{"帮我跑 Wine 数据集 KNN 标准化实验，k=31", "1~30"},
		{"帮我跑 Wine 数据集 KNN 标准化实验，k=3.5", "1~30"},
		{"帮我跑 Wine 数据集 KNN 标准化实验，k=abc", "无法解析 k"},
		{"帮我跑 Wine 数据集 KNN 标准化实验，随机种子 -1", "随机种子"},
		{"帮我跑 Wine 数据集 KNN 标准化实验，seed=abc", "无法解析随机种子"},
		{"帮我按 8:2 划分跑 Wine 数据集 KNN 标准化对比实验", "70%/30%"},
		{"运行 Wine 的 KNN 标准化对比实验，留 20% 的样本作测试集。", "测试集占比 20%"},
		{"运行 Wine 的 KNN 标准化对比实验，使用 80% 的样本训练。", "训练集占比 80%"},
		{"运行 Wine 的 KNN 80-20 划分标准化对比实验", "80:20"},
		{"帮我跑 Wine 数据集 KNN 只做未标准化不要标准化", "不能跳过标准化"},
	}
	for _, c := range cases {
		got := WineExperiment(c.q)
		if !strings.HasPrefix(got, "未运行") {
			t.Errorf("WineExperiment(%q) = %q, want 未运行 prefix", c.q, got)
			continue
		}
		if strings.HasPrefix(got, "已本地") || !strings.Contains(got, c.want) {
			t.Errorf("WineExperiment(%q) = %q, want reason %q", c.q, got, c.want)
		}
		if !strings.Contains(got, "未执行计算") {
			t.Errorf("WineExperiment(%q) missing limitation: %q", c.q, got)
		}
	}
}

func TestWineWordOrderAndKBoundaryRegression(t *testing.T) {
	cases := []struct {
		q      string
		wantK  string
		wantSd string
	}{
		{"解释一下为什么要标准化，并帮我运行 Wine 数据集的 KNN 标准化对比实验", "k=4，", "随机种子 42 "},
		{"为什么标准化影响很大？运行 Wine 数据集的 KNN 标准化对比实验，k=4，随机种子 42。", "k=4，", "随机种子 42 "},
		{"运行 Wine 数据集的 KNN 标准化对比实验，k=4，3句话内总结", "k=4，", "随机种子 42 "},
		{"运行 Wine 数据集的 KNN 标准化对比实验，k=4，一两句话总结", "k=4，", "随机种子 42 "},
		{"用 Wine 跑 KNN 标准化对比实验，3 到 5 句话解释", "k=4，", "随机种子 42 "},
		{"运行 Wine 的 KNN 70-30 划分标准化对比实验", "k=4，", "随机种子 42 "},
	}
	for _, tc := range cases {
		got := WineExperimentSelected(tc.q, "")
		if !strings.HasPrefix(got, "已本地") {
			t.Errorf("WineExperimentSelected(%q) did not run: %q", tc.q, got)
			continue
		}
		if !strings.Contains(got, tc.wantK) || !strings.Contains(got, tc.wantSd) {
			t.Errorf("WineExperimentSelected(%q) missing %q/%q:\n%s", tc.q, tc.wantK, tc.wantSd, got)
		}
	}
}
