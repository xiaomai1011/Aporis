package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/xiaomai1011/Aporis/core/llm"
)

// v2MockProvider provides a rich, deterministic offline learning experience
// covering zero-material Dynamic Handout generation, tool calling, multimodal
// formula crop questions, background concept card distillation & cross-session
// merging, and on-demand quizzes — with zero network cost.
type v2MockProvider struct{}

func newV2MockProvider() *v2MockProvider { return &v2MockProvider{} }

func (*v2MockProvider) Name() string { return "mock" }

func (*v2MockProvider) Capabilities() llm.Capabilities {
	return llm.Capabilities{
		Vision:    true,
		Streaming: true,
		JSONMode:  true,
		Tools:     true,
	}
}

func (p *v2MockProvider) Chat(ctx context.Context, req llm.Request) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{}, err
	}
	sys := mockJoinRole(req.Messages, llm.RoleSystem)
	user := mockLastNonSystemText(req.Messages)
	all := mockJoinAll(req.Messages)

	// 1. Background concept card distillation (JSON mode).
	if req.ResponseFormat != nil && req.ResponseFormat.Type == "json_object" {
		switch {
		case strings.Contains(sys, "概念") || strings.Contains(sys, "提炼") || strings.Contains(sys, "concept"):
			return llm.Response{Content: mockDistillJSON(all, user), Model: "mock", FinishReason: "stop"}, nil
		case strings.Contains(sys, "批改") || strings.Contains(sys, "评分") || strings.Contains(all, "学生作答"):
			return llm.Response{Content: mockQuizGradeJSON(all), Model: "mock", FinishReason: "stop"}, nil
		case strings.Contains(sys, "出题") || strings.Contains(sys, "检验") || strings.Contains(sys, "quiz"):
			return llm.Response{Content: mockQuizGenJSON(all), Model: "mock", FinishReason: "stop"}, nil
		}
	}

	// 1.5. Background zero-friction rolling session memory compaction.
	if strings.Contains(sys, "前情备忘") || strings.Contains(sys, "学习备忘") {
		return llm.Response{
			Content:      "- 背景与目标：学习者正在按步骤循序渐进理解本主题，偏好直觉例子配核心推导。\n- 已讲要点：已完成前期直觉铺垫与核心概念拆分。\n- 待继续：沿右侧动态讲义继续推进并随时检验易混点。",
			Model:        "mock",
			FinishReason: "stop",
		}, nil
	}

	// 2. Quiz hint (plain natural prose, zero L1/L2/L3).
	if strings.Contains(sys, "提示") && !strings.Contains(sys, "update_handout") {
		return llm.Response{
			Content:      "试着先盯住核心前提：这一步依赖什么约束条件，或者把目标状态拆回前一步看看。",
			Model:        "mock",
			FinishReason: "stop",
		}, nil
	}

	// 3. Tool-calling turn for v2 agent.
	if len(req.Tools) > 0 {
		hasToolResult := mockHasRole(req.Messages, llm.RoleTool)
		if !hasToolResult {
			// Zero-material first turn -> initialize Dynamic Handout with stepper widget.
			if strings.Contains(sys, "零资料") || strings.Contains(sys, "尚未挂接") || strings.Contains(user, "动态规划") {
				topic := mockInferTopic(sys, user)
				args := mockHandoutToolArgs(topic)
				return llm.Response{
					Model:        "mock",
					FinishReason: "tool_calls",
					ToolCalls: []llm.ToolCall{{
						ID:        "mock-call-handout-1",
						Name:      "update_handout",
						Arguments: args,
					}},
				}, nil
			}
			// If user explicitly asks to verify facts or formulas without slides, trigger web_verify.
			if strings.Contains(user, "核实") || strings.Contains(user, "查证") {
				q, _ := json.Marshal(map[string]string{"public_query": "PCA principal component analysis variance"})
				return llm.Response{
					Model:        "mock",
					FinishReason: "tool_calls",
					ToolCalls: []llm.ToolCall{{
						ID:        "mock-call-verify-1",
						Name:      "web_verify",
						Arguments: string(q),
					}},
				}, nil
			}
		}
	}

	// 4. Final conversational explanation.
	reply := mockBuildReply(req, sys, user)
	return llm.Response{Content: reply, Model: "mock", FinishReason: "stop"}, nil
}

func (p *v2MockProvider) StreamChat(ctx context.Context, req llm.Request, onChunk llm.StreamCallback) (llm.Response, error) {
	resp, err := p.Chat(ctx, req)
	if err != nil {
		return llm.Response{}, err
	}
	if onChunk == nil || len(resp.ToolCalls) > 0 {
		return resp, nil
	}
	runes := []rune(resp.Content)
	const step = 12
	for i := 0; i < len(runes); i += step {
		if err := ctx.Err(); err != nil {
			return resp, err
		}
		end := i + step
		if end > len(runes) {
			end = len(runes)
		}
		if err := onChunk(llm.StreamChunk{Delta: string(runes[i:end])}); err != nil {
			return resp, err
		}
	}
	_ = onChunk(llm.StreamChunk{FinishReason: resp.FinishReason, Done: true})
	return resp, nil
}

func mockJoinRole(msgs []llm.Message, role string) string {
	var b strings.Builder
	for _, m := range msgs {
		if m.Role == role {
			b.WriteString(m.TextContent())
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func mockJoinAll(msgs []llm.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.TextContent())
		b.WriteByte('\n')
	}
	return b.String()
}

func mockHasRole(msgs []llm.Message, role string) bool {
	for _, m := range msgs {
		if m.Role == role {
			return true
		}
	}
	return false
}

func mockLastNonSystemText(msgs []llm.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == llm.RoleUser {
			return strings.TrimSpace(msgs[i].TextContent())
		}
	}
	return ""
}

func mockInferTopic(sys, user string) string {
	for _, cand := range []string{"动态规划", "主成分分析", "PCA", "KNN", "操作系统", "计算机网络", "线性代数"} {
		if strings.Contains(user, cand) || strings.Contains(sys, cand) {
			return cand
		}
	}
	r := []rune(strings.TrimSpace(user))
	if len(r) > 14 {
		return string(r[:14])
	}
	if len(r) == 0 {
		return "核心概念入门"
	}
	return string(r)
}

func mockHandoutToolArgs(topic string) string {
	payload := map[string]any{
		"title": topic,
		"steps": []map[string]any{
			{"title": "从直觉例子拆掉术语墙", "status": "done", "summary": "先看最小可手算例子"},
			{"title": "只盯最后一步：写出核心关系", "status": "current", "summary": "提炼状态或公式约束"},
			{"title": "适用前提与常见边界坑", "status": "pending", "summary": "确认前提防止误用"},
			{"title": "换题迁移实战", "status": "pending", "summary": "独立验证是否真正掌握"},
		},
		"sections": []map[string]any{
			{
				"heading":    topic + " · 核心直觉",
				"body":       "先不背抽象定义：把问题拆到最后一步，看当前结果如何直接由更小规模的已知状态拼出来。",
				"formula":    `dp[n] = dp[n-1] + dp[n-2]`,
				"sourceNote": "离线演示模式 · 接入联网搜索后自动核实教材来源",
			},
		},
		"widgets": []map[string]any{
			{
				"kind":  "stepper",
				"title": "交互推演 · 爬楼梯填表",
				"data": map[string]any{
					"initial": 1,
					"steps": []map[string]any{
						{
							"caption": "dp[3] = 3",
							"note":    "dp[3] = dp[2] + dp[1] = 2 + 1 = 3。迈上第 3 级只看前两级。",
							"cells": []map[string]any{
								{"label": "dp[1]", "value": "1"},
								{"label": "dp[2]", "value": "2"},
								{"label": "dp[3]", "value": "3", "active": true},
								{"label": "dp[4]", "value": "–"},
								{"label": "dp[5]", "value": "–"},
							},
						},
						{
							"caption": "dp[4] = 5",
							"note":    "dp[4] = dp[3] + dp[2] = 3 + 2 = 5。只盯最后那一脚是从哪两格踩上来的。",
							"cells": []map[string]any{
								{"label": "dp[1]", "value": "1"},
								{"label": "dp[2]", "value": "2"},
								{"label": "dp[3]", "value": "3"},
								{"label": "dp[4]", "value": "5", "active": true},
								{"label": "dp[5]", "value": "–"},
							},
						},
						{
							"caption": "dp[5] = 8",
							"note":    "dp[5] = dp[4] + dp[3] = 5 + 3 = 8。完全不需要重算前面怎么走的。",
							"cells": []map[string]any{
								{"label": "dp[1]", "value": "1"},
								{"label": "dp[2]", "value": "2"},
								{"label": "dp[3]", "value": "3"},
								{"label": "dp[4]", "value": "5"},
								{"label": "dp[5]", "value": "8", "active": true},
							},
						},
					},
				},
			},
		},
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

func mockBuildReply(req llm.Request, sys, user string) string {
	if req.HasImages() {
		return "我看到了你框选出来的公式截图。核心在于约束项保证了方向向量长度为单位长度，避免靠拉长向量制造虚假的大方差：\n\n" +
			"$$L(w, \\lambda) = w^T \\Sigma w - \\lambda(w^T w - 1) \\Rightarrow \\Sigma w = \\lambda w$$\n\n" +
			"求导令梯度为零后，最优方向恰好对应协方差矩阵 $\\Sigma$ 最大特征值的特征向量 [P14]。你可以用自己的话复述一下：为什么必须加上 $\\|w\\|=1$ 这个约束？"
	}
	if strings.Contains(user, "PCA") || strings.Contains(user, "主成分") || strings.Contains(user, "方差") {
		return "在日常里「方差大」像波动不稳定，但在降维压缩里，方差大代表**保留下来的区分信息多**。\n\n" +
			"把高维样本想成飘在空中的点云：如果从某个角度拍一张照片，所有点挤成一团（方差趋近 0），不同样本就糊在一起；挑出把点拉开得最宽的视角，信息损失才最小 [P14]。\n\n" +
			"$$\\max_{\\|w\\|=1} w^T \\Sigma w$$\n\n" +
			"约束 $\\|w\\|=1$ 防止靠拉长向量作弊，最终解出来恰好是协方差矩阵 $\\Sigma$ 最大特征值对应的特征向量 [P14]。注意使用前要先中心化，量纲差异大时需先标准化。"
	}
	if strings.Contains(user, "动态规划") || strings.Contains(sys, "零资料") || strings.Contains(sys, "尚未挂接") {
		return "先不用背定义，顺手问一句：你平时写代码用哪种语言多一点，这次主要是为了面试刷题还是打算法基础？\n\n" +
			"我已经在右侧为你整理好 **4 步动态讲义**。先看最直接的例子：爬楼梯每次迈 1 步或 2 步，走到第 5 级有几种走法？\n\n" +
			"写不出状态转移方程，通常是因为想从第 1 级一路往后穷举。动态规划正好反过来——**只盯最后一步**：站上第 $n$ 级的前一步，只可能是从第 $n-1$ 级迈 1 步，或从第 $n-2$ 级迈 2 步：\n\n" +
			"$$dp[n] = dp[n-1] + dp[n-2]$$\n\n" +
			"可以拖动右侧讲义里的滑块看看填表过程；如果你手头找到 PDF 课件，随时直接拖进窗口就能无缝对照原课件。"
	}
	return fmt.Sprintf("先抓最关键的一步来看「%s」：把它拆成「前提条件 → 核心变换 → 边界约束」三层，就能一眼看出它解决什么问题 [P1]。\n\n如果你想顺手检验自己是否真正理解，可以随时点右上角「考考我」或在输入框敲 `/quiz`。", mockInferTopic(sys, user))
}

func mockDistillJSON(all, user string) string {
	name := "核心概念笔记"
	course := "通用"
	core := "抓准前提条件、核心推导关系与适用边界，避免脱离约束套用结论。"
	aliases := []string{}
	boundaries := []string{"使用前先核对前提假设"}
	pitfalls := []map[string]any{}

	switch {
	case strings.Contains(all, "PCA") || strings.Contains(all, "主成分"):
		name = "PCA 主成分分析"
		course = "机器学习"
		aliases = []string{"PCA", "Principal Component Analysis"}
		core = "在满足 ‖w‖ = 1 的条件下寻找使投影方差 wᵀΣw 最大的正交方向，用于无监督降维并保留最多区分信息。"
		boundaries = []string{"使用前必须中心化", "特征量纲差异大时需先做标准化", "不使用类别标签（区别于 LDA）"}
		pitfalls = []map[string]any{{"description": "容易把 PCA 的最大方差与有监督分类（LDA）混为一谈", "resolved": false}}
	case strings.Contains(all, "动态规划") || strings.Contains(all, "dp["):
		name = "动态规划 · 状态转移"
		course = "算法基础"
		aliases = []string{"DP", "状态转移方程"}
		core = "把大问题拆为重叠子问题，站在终点反推最后一步来源写出递推关系，并缓存子问题答案避免重复计算。"
		boundaries = []string{"需满足最优子结构与无后效性", "先定好最小边界条件与填表顺序"}
	case strings.Contains(all, "KNN") || strings.Contains(all, "近邻"):
		name = "KNN 邻近决策"
		course = "机器学习"
		aliases = []string{"K近邻", "K-Nearest Neighbors"}
		core = "无显式训练阶段，预测时计算目标点与样本的距离，取最近的 k 个邻居投票决定结果。"
		boundaries = []string{"距离对特征尺度高度敏感，需先标准化", "k 过小易过拟合、过大易欠拟合"}
	}

	// Check if an existing candidate card ID appears in prompt for the same concept.
	existingID := ""
	action := "create"
	for _, line := range strings.Split(all, "\n") {
		if strings.Contains(line, name) && strings.Contains(line, "id=") {
			if idx := strings.Index(line, "id="); idx >= 0 {
				rest := line[idx+3:]
				if sp := strings.IndexAny(rest, " ,|]\t\r"); sp > 0 {
					existingID = strings.Trim(rest[:sp], `"'`)
					action = "merge"
					break
				}
			}
		}
	}

	insights := []string{}
	paraphrased := false
	for _, line := range strings.Split(all, "\n") {
		trim := strings.TrimSpace(line)
		if strings.Contains(trim, "我的理解") || strings.Contains(trim, "就像") || strings.Contains(trim, "拍照角度") {
			// Strip leading prompt label if present (e.g. "学生发言：...")
			if idx := strings.Index(trim, "："); idx >= 0 && idx < 24 {
				trim = strings.TrimSpace(trim[idx+len("："):])
			}
			paraphrased = true
			insights = append(insights, trim)
			break
		}
	}

	concepts := []map[string]any{
		{
			"action":              action,
			"existing_card_id":    existingID,
			"canonical_name":      name,
			"aliases":             aliases,
			"course":              course,
			"core_summary":        core,
			"boundaries":          boundaries,
			"student_paraphrased": paraphrased,
			"user_insights":       insights,
			"pitfalls":            pitfalls,
			"related": []map[string]any{
				{"name": "特征标准化", "relation": "prerequisite"},
			},
		},
	}
	if name == "PCA 主成分分析" && !strings.Contains(all, "特征标准化") {
		concepts = append(concepts, map[string]any{
			"action":         "create",
			"canonical_name": "特征标准化",
			"aliases":        []string{"Z-score", "Standardization"},
			"course":         course,
			"core_summary":   "将各特征去均值并除以标准差，消除量纲差异对距离和方差投影的主导偏差。",
			"boundaries":     []string{"统计量必须仅在训练集上拟合再应用到测试集"},
			"related": []map[string]any{
				{"name": "PCA 主成分分析", "relation": "related"},
			},
		})
	}
	payload := map[string]any{"concepts": concepts}
	if strings.Contains(all, "平时写") || strings.Contains(all, "我平时") || strings.Contains(all, "我习惯") {
		for _, line := range strings.Split(all, "\n") {
			trim := strings.TrimSpace(line)
			if (strings.Contains(trim, "平时写") || strings.Contains(trim, "我平时") || strings.Contains(trim, "我习惯")) &&
				!strings.HasPrefix(trim, "规则") && !strings.HasPrefix(trim, "已有") {
				payload["learner_profile_note"] = trim
				break
			}
		}
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

func mockQuizGenJSON(all string) string {
	concept := "PCA 主成分分析"
	q1 := "在主成分分析中，为什么要加上单位长度约束 ‖w‖ = 1？如果不加这个约束，最大化投影方差会发生什么？"
	exp1 := "不加约束时可以通过无限拉长向量 w 让方差无限变大，失去挑选投影方向的意义。"
	page1 := 14
	if strings.Contains(all, "动态规划") {
		concept = "动态规划 · 状态转移"
		q1 = "爬楼梯每次可以走 1 级或 2 级，站在第 n 级往回看，dp[n] 为什么等于 dp[n-1] + dp[n-2]？边界条件该怎么定？"
		exp1 = "到达第 n 级的最后一步只能来自 n-1 迈 1 步或 n-2 迈 2 步，边界 dp[1]=1、dp[2]=2。"
		page1 = 0
	}
	payload := map[string]any{
		"items": []map[string]any{
			{
				"concept_name":   concept,
				"question":       q1,
				"expected":       exp1,
				"check_points":   []string{"说明核心约束或最后一步来源", "给出不满足前提时的后果或边界"},
				"source_page":    page1,
				"source_snippet": "最大方差视角与单位向量约束",
			},
		},
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

func mockQuizGradeJSON(all string) string {
	passed := true
	feedback := "抓住了最关键的约束与推导思路，表述清晰准确。"
	pitfall := ""
	ansSegment := all
	if idx := strings.LastIndex(all, "学生作答"); idx >= 0 {
		ansSegment = all[idx:]
	}
	lower := strings.ToLower(ansSegment)
	if strings.Contains(lower, "不知道") || strings.Contains(lower, "随便") || strings.Contains(lower, "忘") {
		passed = false
		feedback = "这里有个常见混淆点：请回到核心约束条件再看一遍，原课件高亮段落已经为你定位好了。"
		pitfall = "检验作答时对核心前提或约束的作用把握还不够稳固"
	}
	payload := map[string]any{
		"grades": []map[string]any{
			{
				"index":        1,
				"passed":       passed,
				"feedback":     feedback,
				"pitfall_note": pitfall,
			},
		},
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}
