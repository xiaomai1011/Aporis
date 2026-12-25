package pedagogy

import (
	"strings"
	"testing"
)

func TestStudyExperimentRunsFixedKNNStandardization(t *testing.T) {
	for _, q := range []string{
		"跑个 KNN 标准化对比实验",
		"用小样本验证标准化对 KNN 的影响",
	} {
		got := StudyExperiment(q)
		if !strings.HasPrefix(got, "已本地") {
			t.Fatalf("StudyExperiment(%q) = %q, want 已本地 prefix", q, got)
		}
		for _, want := range []string{
			"学习时长（小时）", "成绩（分）", "真实类别",
			"样本1(1小时, 80分)=A", "样本4(4小时, 90分)=A",
			"未标准化：各样本距离 [3.441, 18.090, 8.040, 12.002]；最近邻=样本1，距离=3.441，预测类别=A",
			"均值 2.500小时/75.000分", "总体标准差 1.118小时/11.180分",
			"最近邻=样本3，距离=1.012，预测类别=B",
			"最近邻由 样本1(A) 变为 样本3(B)，类别由 A 变为 B",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("StudyExperiment(%q) missing %q:\n%s", q, want, got)
			}
		}
		if again := StudyExperiment(q); again != got {
			t.Errorf("result not deterministic for %q", q)
		}
	}
}

func TestStudyExperimentRefusesUnsupportedRequests(t *testing.T) {
	cases := []struct {
		q    string
		want string
	}{
		{"不要跑 KNN 标准化实验，先讲解", "否定"},
		{"别帮我做 KNN 标准化对比实验", "否定"},
		{"讲讲标准化对 KNN 的影响", "讲解"},
		{"解释一下 KNN 标准化是什么", "讲解"},
		{"用我自己的数据做 KNN 标准化对比实验", "指定数据"},
		{"拿这组数据验证标准化对 KNN 的影响", "指定数据"},
		{"运行课件里的 KNN 标准化对比实验", "课件"},
		{"帮我跑一下 Wine 数据集的 KNN 标准化实验", "Wine"},
		{"运行 KNN 标准化对比实验代码", "代码"},
		{"用 Python 脚本验证标准化对 KNN 的影响", "Wine 数据集、学生代码"},
	}
	for _, c := range cases {
		got := StudyExperiment(c.q)
		if !strings.HasPrefix(got, "未运行") {
			t.Errorf("StudyExperiment(%q) = %q, want 未运行 prefix", c.q, got)
		}
		if strings.HasPrefix(got, "已本地") || !strings.Contains(got, c.want) {
			t.Errorf("StudyExperiment(%q) = %q, want reason %q", c.q, got, c.want)
		}
		if !strings.Contains(got, "不执行学生代码") || !strings.Contains(got, "仅支持内置固定") {
			t.Errorf("StudyExperiment(%q) missing limitation: %q", c.q, got)
		}
	}
}

func TestStudyExperimentIgnoresUnrelated(t *testing.T) {
	for _, q := range []string{
		"", "今天天气怎么样", "KNN 是什么", "标准化有什么作用",
		"给我出一道不用标准化的 KNN 题", "帮我出个 KNN 选择题",
	} {
		if got := StudyExperiment(q); got != "" {
			t.Errorf("StudyExperiment(%q) = %q, want empty", q, got)
		}
	}
}
