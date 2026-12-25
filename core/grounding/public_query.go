package grounding

import (
	"regexp"
	"strings"
	"unicode"
)

// PublicQueryPlan separates the learner's request to check something online
// from the minimal public query that is safe to send to a search provider.
// Query is empty whenever no safe, self-contained public target can be derived.
type PublicQueryPlan struct {
	Query     string
	Requested bool
	Refused   bool
}

var (
	pqMetaDiscussion = regexp.MustCompile(`(?i)什么叫|什么是|啥叫|是什么意思|什么意思|意思是|指的是|工作原理|原理是什么|为什么|为何|怎么理解|如何理解|举个例子|举例说明|有什么用|概念是什么|定义是什么|这句话|这种话|你说过|你刚才说|刚才说|之前说|你提到|刚才提到|what does .* mean|meaning of`)
	pqSearchTopic    = regexp.MustCompile(`(?i)联网|上网|外网|网上|搜索|搜|查询|核实|查证|查找|查一下|查一查|查查|查最新|网络|请求|请求|http|internet|web search|search online`)
	pqRequestMarker  = regexp.MustCompile(`(?i)联网|上网|外网|网上|在线|搜索|搜|查询|核实|查证|求证|核查|查找|查一下|查一查|查查|查最新|帮我查|请查|verify|fact[ -]?check|search|look\s+(?:it\s+)?up|check\s+online|latest|newest|current version|release notes`)
	// Refusal wins over any later request in the same utterance. Keep the
	// vocabulary broad enough for natural paraphrases without matching ordinary
	// lesson talk such as "不需要标准化".
	pqRefusal       = regexp.MustCompile(`(?i)(?:不|没|没有|勿|别|莫|禁止|避免|停止|拒绝|无需|不必|不用|不要|不准|不许|不可以|不能|不想|不需要|请勿|请别|千万不要|别再)[^。；;！!？?\n]{0,18}(?:联网|上网|外网|网上|在线|搜索|搜|核实|查证|求证|查询|查|找|网络|请求|发送|发出|外发|访问|连接|远程|云端|互联网|internet|web|online|network|request|http|api)|离线|断网|无网|没网|不联网|保持离线|保持断网|offline|air[ -]?gap|no (?:web|internet|network|search|requests?)|without (?:internet|network|search|web|online)|do(?:n't| not) (?:search|go online|send|access)|don't (?:search|go online|send|access)`)
	pqLocalOnly     = regexp.MustCompile(`(?i)(?:请|麻烦)?(?:只|仅|就)(?:用|使用|基于|根据|依据|参考|看|按|按照|依赖|查|搜索|搜)?(?:我|我们)?(?:上传|提供|本地|当前|已有|自己|这份|当前这[份个])?(?:的)?(?:材料|资料|课件|讲义|笔记|内容|文件|文档)|(?:请|麻烦)?(?:只|仅)?用本地(?:内容|资料|课件|材料)|(?:请|麻烦)?用我上传的(?:材料|资料|课件|文件|文档)|(?:use|rely|based)\s+only(?:\s+on)?\s+(?:my\s+|the\s+|uploaded\s+|local\s+)?(?:materials?|uploads?|files?|notes?|slides?|courseware)|only\s+(?:use|from)\s+(?:my\s+|the\s+)?(?:uploaded|local)\s+(?:materials?|files?|notes?|slides?)`)
	pqSoftwareDoc   = regexp.MustCompile(`(?i)^([a-zA-Z][a-zA-Z0-9]{0,22}(?:[-.][a-zA-Z][a-zA-Z0-9]{0,15}){0,2})\s*(?:的)?\s*([a-zA-Z][a-zA-Z0-9_-]{1,23}|K\s*近邻)\s*(?:的)?\s*(默认距离度量|默认距离|距离度量|默认距离算法|默认参数|默认编码|默认值|默认设置|distance metric|default distance metric|default parameters?|default encoding)$`)
	pqLesson        = regexp.MustCompile(`(?i)课件|讲义|原文|笔记|教材|课本|幻灯片|ppt|这页|本页|文中|作业|这道题|本章|资料[里中]|上次留下的问题`)
	pqExplicitWeb   = regexp.MustCompile(`(?i)(?:联网|上网|网上|在线|去外网|用外网)(?:查|搜|搜索|查询|核实|查证|求证|核查)|查官网|查维基|search (?:online|the web|the internet)|web search|look\s+(?:it\s+|this\s+|that\s+)?up(?:\s+[a-z0-9.-]+){0,6}\s+online|check online`)
	pqVerify        = regexp.MustCompile(`(?i)核实|查证|求证|核查|fact[ -]?check|请搜|帮我搜|搜索一下|搜一下|查一下|查一查|帮我查|帮忙查|请查|查询一下|verify`)
	pqFresh         = regexp.MustCompile(`(?i)最新(?:版|版本|消息|情况|发布|数据|进展|动态|价格)|实时(?:数据|价格|行情)|latest (?:version|release|news|update)|current version|newest version|release notes`)
	pqLatestIntent  = regexp.MustCompile(`(?i)最新|latest|newest|current version|发布时间|发布日期|发行时间|release date|release notes`)
	pqRequestFrame  = regexp.MustCompile(`(?i)(?:麻烦|请|帮我|帮忙|请你|你帮我|给我|我想请|想请|我想知道|想知道|我想了解|想了解|我想|想要|想|能否|能不能|可以|可不可以|劳驾|请帮忙)?\s*(?:联网|上网|在网上|网上|在线|去外网|用外网)?\s*(?:搜索一下|搜索|搜一下|搜|查询一下|查询|查证一下|查证|查一下|查一查|查查|查看|核实一下|核实|求证一下|求证|核查一下|核查|确认一下|确认|查)(?:一下|下)?`)
	pqEnglishFrame  = regexp.MustCompile(`(?i)\b(?:please\s+)?(?:(?:can|could|would|will)\s+you\s+)?(?:help\s+me\s+)?(?:search(?:\s+(?:online|the\s+web|the\s+internet))?(?:\s+for)?|look\s+up(?:\s+online)?|check\s+online|fact[ -]?check|verify)\b`)
	pqLineLabel     = regexp.MustCompile(`第[一二三四五六七八九十0-9]+行`)
	pqQuotes        = regexp.MustCompile("[“”\"'‘’「」『』]")
	pqVersionPhrase = regexp.MustCompile(`(?i)最新版本|最新版|最新发布|最新消息|最新情况|最新数据|最新进展|最新动态|最新价格|发布时间|发布日期|发行时间|版本说明|版本信息|版本历史|版本记录|更新说明|更新内容|版本|最新|latest version|latest release|newest version|current version|release date|release notes|latest|newest|release|version`)
	pqQuestionTail  = regexp.MustCompile(`(?i)(?:的)?(?:页面里的表格|页面中的表格|页面表格|网页里的表格|网页表格|文档里的表格|文档表格|页面|网页|表格|获得者|得主|信息|情况|内容|介绍|说明|定义|原理|用法|区别|作用|特点|历史|记录|新闻|消息|数据|进展|动态|价格|发布时间|发布日期)$|(?:是什么|是啥|有多少|多少|怎样|如何|吗|呢)$`)
	pqFillerPrefix  = regexp.MustCompile(`^(?:\s|请|麻烦|帮我|帮忙|请你|你帮我|给我|我想请|想请|我想知道|想知道|我想了解|想了解|我想|想要|想|请问|告诉我|了解一下|看看|看一下|关于|有关)+`)
	pqEnglishPrefix = regexp.MustCompile(`(?i)^(?:the|a|an|please)\s+`)
	pqClauseSplit   = regexp.MustCompile(`[\n。；;！!？?，,]+`)
	// Match only complete, short topic shapes. Never "clean" a phone
	// number, student record, or pasted paragraph into a search phrase.
	pqSoftware     = regexp.MustCompile("^[a-zA-Z][a-zA-Z0-9]{0,22}(?:[-.][a-zA-Z][a-zA-Z0-9]{0,15}){0,2}(?: [0-9]{1,2}(?:[.][0-9]{1,3}){1,2})?$")
	pqPublicTopic  = regexp.MustCompile("^(?:[12][0-9]{3} *年 *)?[\\p{Han}]{2,15}(?:奖|定理|算法|定律|公约|标准)$")
	pqDigits       = regexp.MustCompile("[0-9]{4}")
	pqTechnical    = regexp.MustCompile("^[A-Z]{2,8}$")
	pqRecent       = regexp.MustCompile("(最近的消息|最新消息|最新动态|最新进展|latest news)$")
	pqTopicHeading = regexp.MustCompile("(?i)(版本说明|版本信息|更新说明|release notes)$")
)

// AnalyzePublicQuery inspects a learner utterance and derives the smallest
// public search target it contains. It is deliberately conservative: private
// details, vague references, meta discussion, refusals and long pasted blocks
// degrade to an empty Query instead of forwarding the original text.
func AnalyzePublicQuery(question string) PublicQueryPlan {
	raw := strings.TrimSpace(question)
	if raw == "" {
		return PublicQueryPlan{}
	}
	// Quoted or discussed search wording ("你刚才说‘帮我查一下’是什么意思")
	// is not itself a request. Check before treating request verbs as intent.
	if pqMetaDiscussion.MatchString(raw) && (pqSearchTopic.MatchString(raw) || pqRequestMarker.MatchString(raw)) {
		return PublicQueryPlan{}
	}

	// Refusal is evaluated first and is sticky: once the learner declines
	// network access, a later "顺便帮我查最新版" must not override it.
	refused := pqRefusal.MatchString(raw) || pqLocalOnly.MatchString(raw)
	work := raw
	if refused {
		work = pqRefusal.ReplaceAllString(work, " ")
		work = pqLocalOnly.ReplaceAllString(work, " ")
		work = strings.TrimSpace(work)
	}
	if work == "" {
		return PublicQueryPlan{Refused: refused}
	}
	if pqMetaDiscussion.MatchString(work) && (pqSearchTopic.MatchString(work) || pqRequestMarker.MatchString(work)) {
		return PublicQueryPlan{Refused: refused}
	}

	lessonBound := pqLesson.MatchString(work)
	explicit := pqExplicitWeb.MatchString(work)
	generic := pqVerify.MatchString(work) || pqFresh.MatchString(work)
	requested := explicit || (generic && !lessonBound)
	if !requested {
		return PublicQueryPlan{Refused: refused}
	}

	plan := PublicQueryPlan{Requested: true, Refused: refused}
	if refused {
		return plan
	}
	// Only an explicitly labelled version heading can complete an
	// immediately following subjectless request. No arbitrary context.
	var heading, query string
	for _, clause := range pqClauseSplit.Split(work, -1) {
		clause = strings.TrimSpace(pqQuotes.ReplaceAllString(clause, ""))
		if clause == "" {
			continue
		}
		isRequest := pqExplicitWeb.MatchString(clause) || pqVerify.MatchString(clause) || pqFresh.MatchString(clause)
		recent := pqRecent.FindString(clause)
		subject := cleanPublicSubject(strings.TrimSuffix(clause, recent))
		if !isRequest {
			heading = ""
			if pqTopicHeading.MatchString(clause) && pqSoftware.MatchString(subject) {
				heading = subject
			}
			continue
		}
		version := recent == "" && pqLatestIntent.MatchString(clause)
		if subject == "" && version {
			subject = heading
		}
		docQuery := false
		if canonical, ok := canonicalSoftwareDoc(subject); ok {
			subject, version, docQuery = canonical, false, true
		}
		if query != "" || (!docQuery && !validPublicSubject(subject, version || recent != "")) {
			return plan
		}
		query = subject
		switch {
		case recent != "":
			query += " " + recent
		case version && strings.Contains(clause, "发布时间") && !strings.Contains(clause, "最新"):
			query += " 发布时间"
		case version && containsHan(question):
			query += " 最新版本"
		case version:
			query += " latest release"
		}
	}
	plan.Query = query
	return plan
}

// canonicalSoftwareDoc recognizes only an exact, fully anchored software/library
// plus public symbol and documentation attribute phrase. It never extracts a
// subject out of private prose, so no learner identifiers or excerpts can leak.
func canonicalSoftwareDoc(subject string) (string, bool) {
	m := pqSoftwareDoc.FindStringSubmatch(strings.TrimSpace(subject))
	if len(m) != 4 {
		return "", false
	}
	lib, symbol, attr := m[1], strings.TrimSpace(m[2]), strings.TrimSpace(m[3])
	if (!pqSoftware.MatchString(lib) && !pqTechnical.MatchString(lib)) || pqDigits.MatchString(lib) || pqDigits.MatchString(symbol) {
		return "", false
	}
	if strings.EqualFold(symbol, "knn") || strings.EqualFold(symbol, "k-nn") || strings.Contains(symbol, "近邻") {
		symbol = "KNN"
	}
	switch strings.ToLower(attr) {
	case "默认距离度量", "默认距离", "距离度量", "默认距离算法", "distance metric":
		attr = "默认距离度量"
	}
	return lib + " " + symbol + " " + attr, true
}

func cleanPublicSubject(clause string) string {
	s := pqLineLabel.ReplaceAllString(clause, " ")
	s = pqQuotes.ReplaceAllString(s, " ")
	s = pqRequestFrame.ReplaceAllString(s, " ")
	s = pqEnglishFrame.ReplaceAllString(s, " ")
	s = pqVersionPhrase.ReplaceAllString(s, " ")
	s = pqQuestionTail.ReplaceAllString(s, " ")
	s = normalizeSpace(s)
	for i := 0; i < 3; i++ {
		trimmed := strings.TrimSpace(pqFillerPrefix.ReplaceAllString(s, ""))
		trimmed = strings.TrimSpace(pqEnglishPrefix.ReplaceAllString(trimmed, ""))
		trimmed = strings.Trim(trimmed, " 的之，,。；;：:()（）[]【】")
		if trimmed == s {
			break
		}
		s = trimmed
	}
	s = pqQuestionTail.ReplaceAllString(s, "")
	s = strings.Trim(s, " 的之，,。；;：:()（）[]【】")
	return normalizeSpace(s)
}

func validPublicSubject(s string, software bool) bool {
	if pqDigits.MatchString(s) && !pqPublicTopic.MatchString(s) {
		return false
	}
	if software {
		return pqSoftware.MatchString(s)
	}
	return pqPublicTopic.MatchString(s) || pqTechnical.MatchString(s)
}

func normalizeSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
