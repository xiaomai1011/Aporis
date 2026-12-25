package pedagogy

import (
	"strings"
	"testing"
)

func TestLearningToolEvidenceArithmetic(t *testing.T) {
	cases := []struct {
		q    string
		want string
	}{
		{"帮我验算 (3-2)^2+(2-1)^2", "输出 = 2。"},
		{"计算 3*7+1", "输出 = 22。"},
		{"计算 -2.5*4+1.5", "输出 = -8.5。"},
		{"算一算 10/4", "输出 = 2.5。"},
		{"计算 3×7+1等于多少？", "输出 = 22。"},
		{"求值 2^3^2", "输出 = 512。"},
	}
	for _, c := range cases {
		got := LearningToolEvidence(c.q)
		if !strings.Contains(got, c.want) {
			t.Errorf("LearningToolEvidence(%q) = %q, want contains %q", c.q, got, c.want)
		}
	}
}

func TestLearningToolEvidenceArithmeticFailures(t *testing.T) {
	got := LearningToolEvidence("计算 1/(3-3)")
	if !strings.Contains(got, "除数为零") || !strings.Contains(got, "(3-3)") {
		t.Errorf("division by zero = %q", got)
	}
	tooLong := "计算 " + strings.Repeat("1+", 130) + "1"
	if got := LearningToolEvidence(tooLong); !strings.Contains(got, "容量限制") || !strings.Contains(got, "未完成") {
		t.Errorf("overlong expression = %q", got)
	}
}

func TestLearningToolEvidenceDistance(t *testing.T) {
	got := LearningToolEvidence("求点 (1,2) 与 (4,6) 的欧式距离")
	if !strings.Contains(got, "(1, 2) 与 (4, 6)") || !strings.Contains(got, "d = 5") {
		t.Errorf("distance = %q", got)
	}
	got = LearningToolEvidence("(-1,-2) 和 (2,2) 的距离是多少")
	if !strings.Contains(got, "d = 5") {
		t.Errorf("negative distance = %q", got)
	}
	if got := LearningToolEvidence("计算 (1,2) 与 (4,6) 的距离"); !strings.Contains(got, "d = 5") {
		t.Errorf("distance with trigger = %q", got)
	}
}

func TestLearningToolEvidenceStats(t *testing.T) {
	got := LearningToolEvidence("数据 2, 4, 4, 4, 5, 5, 7, 9 的均值和总体方差、标准差和Z分数")
	for _, want := range []string{
		"均值 = 5；",
		"总体方差 = 4；",
		"总体标准差 = 2；",
		"Z分数 = [-1.5, -0.5, -0.5, -0.5, 0, 0, 1, 2]",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("stats missing %q: %q", want, got)
		}
	}
	got = LearningToolEvidence("求 -1, 0, 1 的平均值")
	if !strings.Contains(got, "均值 = 0") {
		t.Errorf("negative mean = %q", got)
	}
	got = LearningToolEvidence("数据 2, 2 的标准差和Z分数")
	if !strings.Contains(got, "总体标准差 = 0") || !strings.Contains(got, "Z分数无定义") {
		t.Errorf("zero std = %q", got)
	}
}

func TestLearningToolEvidenceLimitsAndNonTrigger(t *testing.T) {
	nonTriggers := []string{
		"",
		"帮我验算一下这个方程",
		"计算一下这道题的思路",
		"均值有什么意义？",
		"请解释方差的概念",
		"3*7+1 是多少",
		"帮我打开文件并执行计算 rm -rf",
		"求 (1,2) 与 (4,6) 的中点",
	}
	for _, q := range nonTriggers {
		if got := LearningToolEvidence(q); got != "" && !strings.Contains(got, "未完成") {
			t.Errorf("unexpected trigger for %q: %q", q, got)
		}
		if got := LearningToolEvidence(q); strings.Contains(got, "输出") {
			t.Errorf("guessed output for %q: %q", q, got)
		}
	}

	var nums []string
	for i := 0; i < 65; i++ {
		nums = append(nums, "1")
	}
	got := LearningToolEvidence("数据 " + strings.Join(nums, ",") + " 的均值")
	if !strings.Contains(got, "超过容量限制") {
		t.Errorf("capacity = %q", got)
	}
}

func TestLearningToolStatsOnlyExplicitData(t *testing.T) {
	got := LearningToolEvidence("数据 2, 4, 6 的均值，共 3 个点，见第 16 页，K=3")
	for _, want := range []string{"输入 [2, 4, 6]", "均值 = 4"} {
		if !strings.Contains(got, want) {
			t.Errorf("stats missing %q: %q", want, got)
		}
	}
	for _, bad := range []string{"16", "K=3"} {
		if strings.Contains(got, bad) {
			t.Errorf("non-data leaked %q: %q", bad, got)
		}
	}
	got = LearningToolEvidence("根据 [2, 4, 4, 4, 5, 5, 7, 9]（第16页，K=3）求均值和标准差")
	for _, want := range []string{"输入 [2, 4, 4, 4, 5, 5, 7, 9]", "均值 = 5", "总体标准差 = 2"} {
		if !strings.Contains(got, want) {
			t.Errorf("bracket stats missing %q: %q", want, got)
		}
	}
	for _, q := range []string{
		"数据有 3 个点，第 16 页，K=3，求均值",
		"[1,2] 和 [3,4] 的均值",
		"数据 1,2，另有 3,4 的均值",
		"[第16页 1,2,3] 的均值",
		"均值 [1] 和 2",
	} {
		if got := LearningToolEvidence(q); got != "" {
			t.Errorf("ambiguous stats for %q = %q, want empty", q, got)
		}
	}
}

func TestLearningToolDistanceRejectsNonEuclidAndAmbiguity(t *testing.T) {
	for _, q := range []string{
		"求 (1,2) 与 (4,6) 的曼哈顿距离",
		"计算 (1,2) 与 (4,6) 的切比雪夫距离",
		"求 (1,2) 与 (4,6) 的闵可夫斯基距离",
		"求 (1,2)、(4,6) 与 (0,0) 的距离",
		"求 (1,2) 到 (4,6) 的距离，再算 (0,0) 到 (1,1) 的距离",
		"求 (1,2) 与 (4,6) 的曼哈顿距离和欧氏距离",
	} {
		if got := LearningToolEvidence(q); got != "" {
			t.Errorf("LearningToolEvidence(%q) = %q, want empty", q, got)
		}
	}
}
