package pedagogy

import (
	"fmt"
	"math"
	"strings"
)

// StudyExperiment 只在学生明确要求本地运行 KNN 与标准化对比实验时，
// 用内置固定小样本实际计算均值标准化与 k=1 最近邻；不解析学生数据、
// 不执行代码、不访问课件或网络。无关请求返回空串。

const (
	studyExpOKPrefix, studyExpSkippedPrefix = "已本地", "未运行"
)

type studyExpSample struct {
	name, label string
	x1, x2      float64
}

func StudyExperiment(question string) string {
	q := strings.TrimSpace(question)
	if q == "" {
		return ""
	}
	lower := strings.ToLower(q)
	if !strings.Contains(lower, "knn") && !strings.Contains(lower, "k近邻") &&
		!strings.Contains(lower, "k-近邻") && !strings.Contains(lower, "k 近邻") {
		return ""
	}
	if !strings.Contains(lower, "标准化") && !studyExpHasAny(lower, []string{"z-score", "zscore"}) {
		return ""
	}
	activity := studyExpHasAny(lower, []string{
		"实验", "验证", "跑", "运行", "实测", "演示", "试试", "试一下", "做一", "动手",
		"对比", "比较", "影响", "作用", "效果", "讲解", "解释", "讲讲", "讲一下",
		"说说", "介绍", "原理", "是什么", "为什么", "含义", "概念", "定义", "区别",
	})
	if !activity {
		return ""
	}
	switch {
	case studyExpHasAny(lower, []string{
		"不用跑", "不用做", "先不跑", "别运行", "不必运行", "不要跑", "别跑", "不要做", "别做", "别帮我", "不要帮我", "别弄", "不要弄", "不想做", "别搞", "不做实验", "不运行", "不要运行", "不要实验",
		"不用实验", "不需要实验", "不要执行", "不要验证", "不用验证", "别验证", "不想跑",
		"不要对比", "不对比", "停止实验", "禁止运行", "不要演示", "别演示",
	}):
		return studyExpRefuse("收到否定或停止要求，未执行该实验")
	case studyExpHasAny(lower, []string{
		"我的数据", "我自己的", "自己的数据", "自备数据", "自备样本", "给定数据",
		"以下数据", "下面的数据", "这组数据", "这些数据", "用我提供", "按我提供",
		"自定义数据", "我给的",
	}):
		return studyExpRefuse("不处理指定数据，未在你提供的数据上运行")
	case studyExpHasAny(lower, []string{
		"课件", "讲义", "幻灯片", "ppt", "教材里的代码", "课程代码", "实验指导书",
	}):
		return studyExpRefuse("不运行课件、讲义或其中的代码，未执行")
	case strings.Contains(lower, "wine") || strings.Contains(lower, "红酒") || studyExpHasAny(lower, []string{
		"代码", "脚本", "python", "程序", "编程", "命令行", "运行学生",
	}):
		return studyExpRefuse("不运行 Wine 数据集、学生代码或外部脚本，未执行")
	}
	strongRun := studyExpHasAny(lower, []string{
		"跑", "运行", "做个", "验证", "实测", "演示", "试试", "试一下", "做一", "动手",
	})
	if !strongRun {
		return studyExpRefuse("这是讲解或泛问请求，未运行实验")
	}
	return studyExpRun()
}

func studyExpHasAny(s string, keys []string) bool {
	for _, k := range keys {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

func studyExpRefuse(reason string) string {
	return fmt.Sprintf("%s：%s。本地实验仅支持内置固定 4 样本 KNN 标准化对比，不执行学生代码、不读取课件、不访问 Wine 数据集或外部数据，也不处理自定义数据；标准化按训练集均值与总体标准差缩放特征，可能改变距离主导特征与最近邻，但结论只对该小样本成立。", studyExpSkippedPrefix, reason)
}

func studyExpRun() string {
	samples := []studyExpSample{
		{name: "样本1", label: "A", x1: 1, x2: 80},
		{name: "样本2", label: "B", x1: 2, x2: 60},
		{name: "样本3", label: "B", x1: 3, x2: 70},
		{name: "样本4", label: "A", x1: 4, x2: 90},
	}
	q := studyExpSample{x1: 3.8, x2: 78}
	var sum1, sum2 float64
	for _, s := range samples {
		sum1 += s.x1
		sum2 += s.x2
	}
	mean1 := sum1 / float64(len(samples))
	mean2 := sum2 / float64(len(samples))
	var var1, var2 float64
	for _, s := range samples {
		var1 += (s.x1 - mean1) * (s.x1 - mean1)
		var2 += (s.x2 - mean2) * (s.x2 - mean2)
	}
	std1 := math.Sqrt(var1 / float64(len(samples)))
	std2 := math.Sqrt(var2 / float64(len(samples)))
	if std1 == 0 || std2 == 0 {
		return studyExpRefuse("固定小样本特征标准差为零，无法标准化")
	}
	rawIdx, rawDist, rawDists := studyExpNearest(samples, q, false, mean1, mean2, std1, std2)
	stdIdx, stdDist, stdDists := studyExpNearest(samples, q, true, mean1, mean2, std1, std2)
	raw, std := samples[rawIdx], samples[stdIdx]
	return fmt.Sprintf(
		"%s运行 KNN 标准化对比实验（固定 4 个训练样本，k=1，欧氏距离；全部在本机进程内计算，不执行代码或联网）。\n"+
			"特征与单位：特征1=学习时长（小时），特征2=成绩（分）。\n"+
			"训练样本（括号内为真实类别）：样本1(1小时, 80分)=A；样本2(2小时, 60分)=B；样本3(3小时, 70分)=B；样本4(4小时, 90分)=A。\n"+
			"查询点：(3.8小时, 78分)。\n"+
			"未标准化：各样本距离 [%s]；最近邻=%s，距离=%.3f，预测类别=%s。\n"+
			"训练集均值标准化（均值 %.3f小时/%.3f分，总体标准差 %.3f小时/%.3f分）：各样本距离 [%s]；最近邻=%s，距离=%.3f，预测类别=%s。\n"+
			"对比：最近邻由 %s(%s) 变为 %s(%s)，类别由 %s 变为 %s；仅对该固定小样本成立，不代表所有数据。",
		studyExpOKPrefix,
		studyExpJoinDists(rawDists), raw.name, rawDist, raw.label,
		mean1, mean2, std1, std2,
		studyExpJoinDists(stdDists), std.name, stdDist, std.label,
		raw.name, raw.label, std.name, std.label, raw.label, std.label,
	)
}

func studyExpNearest(samples []studyExpSample, q studyExpSample, standardize bool, mean1, mean2, std1, std2 float64) (int, float64, []float64) {
	dists := make([]float64, len(samples))
	best, bestDist := 0, math.Inf(1)
	qx1, qx2 := q.x1, q.x2
	if standardize {
		qx1 = (qx1 - mean1) / std1
		qx2 = (qx2 - mean2) / std2
	}
	for i, s := range samples {
		x1, x2 := s.x1, s.x2
		if standardize {
			x1 = (x1 - mean1) / std1
			x2 = (x2 - mean2) / std2
		}
		d := math.Hypot(x1-qx1, x2-qx2)
		dists[i] = d
		if d < bestDist {
			best, bestDist = i, d
		}
	}
	return best, bestDist, dists
}

func studyExpJoinDists(values []float64) string {
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = fmt.Sprintf("%.3f", v)
	}
	return strings.Join(out, ", ")
}
