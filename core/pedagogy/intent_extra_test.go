package pedagogy

import (
	"context"
	"testing"

	"github.com/xiaomai1011/Aporis/core/llm"
)

func TestExtraPlanPracticeIntentBoundaries(t *testing.T) {
	positives := []struct {
		q    string
		tool string
	}{
		{"不用标准化，帮我出一道 KNN 题", StudyPlanPractice},
		{"我想练一道 KNN 题，先别给提示", StudyPlanPractice},
		{"帮我出一道不用标准化的 KNN 题，不要给答案", StudyPlanPractice},
		{"给我出一道 KNN 题", StudyPlanPractice},
		{"给我出一道 KNN 题，先别告诉我答案。", StudyPlanPractice},
		{"我准备好了，来一道 KNN 单选题。", StudyPlanPractice},
		{"来道 KNN 选择题吧。", StudyPlanPractice},
		{"给我出一道关于最短路径问题的选择题", StudyPlanPractice},
		{"帮我出一道关于 KNN 标准化问题的选择题，先别给提示", StudyPlanPractice},
		{"考考我没听懂的部分", StudyPlanPractice},
		{"不用标准化，帮我出三道 KNN 题", StudyPlanPaper},
		{"给我出一套 KNN 题", StudyPlanPaper},
	}
	for _, c := range positives {
		if plan, ok := PlanPractice(c.q); !ok || plan.Tool != c.tool {
			t.Errorf("PlanPractice(%q) = %+v, %v; want %s", c.q, plan, ok, c.tool)
		}
	}
	negatives := []string{
		"出题时为什么要用选择题？",
		"出题时可以不出选择题吗？",
		"出题的时候该注意什么问题",
		"可以不出选择题吗？",
		"先别出题，把这一步讲清楚",
		"先讲重点，不要考我",
		"我不想练题，先解释概念",
		"出题是什么意思",
		"这题怎么理解，先别出题",
		"等我说准备好了，再给我出一道 KNN 题。",
		"先别考我，等下再出题。",
		"假设我对你说，给我出一道 KNN 题。",
		"我说的是“给我出一道 KNN 题”，这句话怎么翻译？",
		"出一道题之前先讲概念",
		"最短路径问题怎么理解？",
		"出题时关于最短路径问题要注意什么？",
	}
	for _, q := range negatives {
		if plan, ok := PlanPractice(q); ok {
			t.Errorf("PlanPractice(%q) = %+v, want no practice intent", q, plan)
		}
	}
}

func TestExtraPlanStudyCodeDescriptionVsRequest(t *testing.T) {
	provider := &llm.MockProvider{}
	desc := "我运行这段代码时出了错，能告诉我原因吗？\n```python\nprint(1 / 0)\n```"
	plan := PlanStudy(context.Background(), provider, desc, false)
	if plan.Tool != studyPlanToolLesson || plan.Code != "" {
		t.Fatalf("description routed to %+v, want lesson without execution", plan)
	}
	desc2 := "运行这段代码时出了错，能告诉我原因吗？\n```python\nprint(1 / 0)\n```"
	plan = PlanStudy(context.Background(), provider, desc2, false)
	if plan.Tool != studyPlanToolLesson || plan.Code != "" {
		t.Fatalf("description without subject routed to %+v, want lesson", plan)
	}
	req := "帮我运行并解释这段代码：\n```python\nprint(1)\n```"
	plan = PlanStudy(context.Background(), provider, req, false)
	if plan.Tool != studyPlanToolCode || plan.Code != "print(1)" {
		t.Fatalf("explicit run+explain plan = %+v, want code route", plan)
	}
}

func TestExtraPlanStudyDistanceHomeworkAndExamLimits(t *testing.T) {
	provider := &llm.MockProvider{}
	for _, q := range []string{
		"帮我验算作业里 (1,2) 与 (4,6) 的欧氏距离",
		"作业里求 (1,2) 与 (4,6) 的距离",
		"作业里要算 12, 14, 16, 18 的均值和标准差，帮我验算一下",
		"作业里要验算 (18+24)/7 等于多少",
		"作业里帮我验算 (18+24)/7",
		"作业里帮我验算 12,14,16,18 的均值和标准差",
	} {
		plan := PlanStudy(context.Background(), provider, q, false)
		if plan.Tool != studyPlanToolCalculate {
			t.Errorf("PlanStudy(%q) = %q, want calculate", q, plan.Tool)
		}
	}
	for _, q := range []string{
		"考试里求 (1,2) 与 (4,6) 的欧氏距离",
		"试卷里计算 (1,2) 与 (4,6) 的距离",
		"作业里怎么求 (1,2) 与 (4,6) 的欧氏距离",
		"考试会考怎么计算 2+3 吗",
	} {
		plan := PlanStudy(context.Background(), provider, q, false)
		if plan.Tool != studyPlanToolLesson {
			t.Errorf("PlanStudy(%q) = %q, want lesson (exam/how-to protection)", q, plan.Tool)
		}
	}
}

func TestExtraPlanStudyWineAccuracyAndNoContextRerun(t *testing.T) {
	provider := &llm.MockProvider{}
	for _, q := range []string{
		"用 Wine 数据集做 KNN 分类准确率实验",
		"帮我测一下 Wine 数据集 KNN 分类准确率",
	} {
		plan := PlanStudy(context.Background(), provider, q, false)
		if plan.Tool != studyPlanToolWine {
			t.Errorf("PlanStudy(%q) = %q, want wine", q, plan.Tool)
		}
	}
	for _, q := range []string{
		"Wine 数据集 KNN 分类准确率是多少？",
		"解释一下 Wine 数据集 KNN 分类准确率",
		"不要跑 Wine 数据集 KNN 分类准确率实验",
		"再跑一次",
		"再跑一次这个实验",
	} {
		plan := PlanStudy(context.Background(), provider, q, false)
		if plan.Tool != studyPlanToolLesson {
			t.Errorf("PlanStudy(%q) = %q, want lesson", q, plan.Tool)
		}
	}
	if got := len(provider.Calls()); got != 0 {
		t.Fatalf("provider calls = %d, want 0 (no extra model calls)", got)
	}
}

func TestExtraPlanStudyHowToVsExecutionInstruction(t *testing.T) {
	provider := &llm.MockProvider{}
	for _, q := range []string{
		"先别切换工具，帮我讲一下 KNN 标准化实验怎么跑。",
		"KNN 标准化实验怎么跑？",
		"先别切换工具，解释一下 Wine 的 KNN 标准化实验怎么运行",
	} {
		plan := PlanStudy(context.Background(), provider, q, false)
		if plan.Tool != studyPlanToolLesson {
			t.Errorf("PlanStudy(%q) = %q, want lesson", q, plan.Tool)
		}
	}
	for _, q := range []string{
		"KNN 标准化实验怎么跑，帮我跑一下",
		"先别切换工具，帮我运行 Wine 的 KNN 标准化实验",
	} {
		plan := PlanStudy(context.Background(), provider, q, false)
		if plan.Tool != studyPlanToolDemo && plan.Tool != studyPlanToolWine {
			t.Errorf("PlanStudy(%q) = %q, want explicit demo/wine execution", q, plan.Tool)
		}
	}
}

func TestExtraPlanPracticeQuestionWordBoundary(t *testing.T) {
	for _, q := range []string{
		"出现了什么问题",
		"出了什么问题",
		"出了什么问题？",
		"我想一个问题",
		"这段代码会输出什么问题？",
	} {
		if plan, ok := PlanPractice(q); ok {
			t.Errorf("PlanPractice(%q) = %+v, want no practice intent", q, plan)
		}
	}
	for _, q := range []string{
		"给我出一道关于最短路径问题的选择题",
		"帮我出一道关于 KNN 标准化问题的选择题，先别给提示",
	} {
		if plan, ok := PlanPractice(q); !ok || plan.Tool != StudyPlanPractice {
			t.Errorf("PlanPractice(%q) = %+v, %v; want practice", q, plan, ok)
		}
	}
}
