package main

import (
	"regexp"
	"strings"

	"github.com/xiaomai1011/Aporis/core/grounding"
	"github.com/xiaomai1011/Aporis/core/llm"
)

var (
	// A whole-turn offline/network ban is stronger than "don't search": it
	// forbids sending the question to the configured remote teacher too.
	offlineTurnMeta       = regexp.MustCompile(`(?i)什么叫|什么是|啥叫|是什么意思|什么意思|意思是|指的是|工作原理|原理是什么|为什么|为何|怎么理解|如何理解|举个例子|举例说明|有什么用|概念是什么|定义是什么|这句话|这种话|怎么翻译|你说过|你刚才说|刚才说|之前说|你提到|刚才提到|what does .* mean|meaning of`)
	offlineTurnRule       = regexp.MustCompile(`(?i)保持离线|保持断网|全程离线|整轮离线|这轮离线|本轮离线|这次离线|完全离线|彻底离线|离线模式|离线回答|离线讲解|离线完成|离线进行|离线处理|离线作答|离线运行|离线使用|只用离线|仅用离线|请离线|不联网|不要联网|别联网|禁止联网|不得联网|不许联网|不能联网|不准联网|不要上网|别上网|禁止上网|不要访问网络|禁止访问网络|请勿访问网络|勿访问网络|别访问网络|不能访问网络|不得访问网络|不许访问网络|不准访问网络|不可以访问网络|不要连接网络|请勿连接网络|断开网络|断网|无网|禁用网络|关闭网络|禁止网络|请勿联网|勿联网|请勿上网|勿上网|请勿发出|勿发出|请勿发送|勿发送|请勿调用|勿调用|(?:不要|别|禁止|不得|不能|不许|不准|请勿|勿)(?:把[^。；;，,\n]{0,16})?(?:发给|发送给|发送至|发到|发往|传给|提交给|上传给|上传到|交给)(?:远程|模型|云端|外网|网络|服务器)|不要发出[^。；;\n]{0,16}(?:网络|请求|联网)|不得发出[^。；;\n]{0,16}(?:网络|请求|联网)|禁止发出[^。；;\n]{0,16}(?:网络|请求|联网)|不要发送[^。；;\n]{0,16}(?:网络|请求|联网|数据|内容)|不得发送[^。；;\n]{0,16}(?:网络|请求|联网|数据|内容)|禁止发送[^。；;\n]{0,16}(?:网络|请求|联网|数据|内容)|不要发起[^。；;\n]{0,16}(?:网络|请求)|不得发起[^。；;\n]{0,16}(?:网络|请求)|不要请求网络|禁止请求网络|不要调用远程|不能调用远程|不得调用远程|不要使用远程|不能使用远程|禁止调用远程|不要调用模型|不能调用模型|不得调用模型|不要调用\s*api|不要调用接口|不调用模型|不调用\s*api|禁止出站|不要出站|禁止外发|不要外发|不得外发|不要发出任何|不得发出任何|不要发起任何|\b(?:stay|keep|remain|work|run|operate)\s+offline\b|\b(?:fully|completely|entirely|purely)\s+offline\b|\boffline\s+only\b|\bno\s+(?:network|internet|web)\s*(?:requests?|access|calls?)?\b|\bwithout\s+(?:any\s+)?(?:network|internet|web|online)\b|\b(?:do\s+not|don't|never|must\s+not|cannot|can't)\s+(?:make|send|issue|access|use|call)\s+(?:any\s+)?(?:network|internet|web|remote|online|api|http|requests?)\b|\bair[ -]?gap(?:ped)?\b`)
	offlineTurnBare       = regexp.MustCompile(`(?i)(?:^|[。；;，,\n])\s*(?:这轮|本轮|这次|全程|整轮|完全|彻底)?\s*(?:离线|断网)\s*(?:$|[。；;，,！!\n])`)
	offlineTurnImperative = regexp.MustCompile(`(?i)(?:这轮|本轮|这次|全程|整轮)\s*(?:保持离线|保持断网|离线|断网|不要|别|禁止|不得|请勿)|(?:请|麻烦)\s*(?:保持离线|保持断网|离线|勿|不要)`)
	offlineTurnQuoteMeta = regexp.MustCompile(`(?i)什么意思|是什么意思|怎么翻译|翻译|这句话|这种话|你说过|你刚才说|刚才说|之前说|你提到|刚才提到|what does .* mean|meaning of`)
	offlineQuotedSpanRe  = regexp.MustCompile(`“[^”]*”|「[^」]*」|『[^』]*』|"[^"]*"|'[^']*'`)
	offlineClauseSplit   = regexp.MustCompile(`[。；;！!？?，,\n]+`)
)

// turnRequiresOffline reports an explicit whole-turn offline or no-network
// instruction. Ordinary lesson questions ("离线学习是什么？"), search-only
// limits ("不要搜索", "只用本页") and local code execution stay untouched.
func turnRequiresOffline(question string) bool {
	q := strings.TrimSpace(question)
	if q == "" {
		return false
	}
	if offlineTurnQuoteMeta.MatchString(q) {
		q = offlineQuotedSpanRe.ReplaceAllString(q, " ")
	}
	for _, clause := range offlineClauseSplit.Split(q, -1) {
		clause = strings.TrimSpace(clause)
		if clause == "" {
			continue
		}
		ruleAt := offlineTurnRule.FindStringIndex(clause)
		bareAt := offlineTurnBare.FindStringIndex(clause)
		directiveAt := -1
		if ruleAt != nil {
			directiveAt = ruleAt[0]
		}
		if bareAt != nil && (directiveAt < 0 || bareAt[0] < directiveAt) {
			directiveAt = bareAt[0]
		}
		if directiveAt < 0 {
			continue
		}
		// Only meta discussion within the same short sub-clause ("为什么不能联网搜索？",
		// "你刚才说保持离线是什么意思") can suppress the directive; an earlier question
		// in another sub-clause ("为什么 KNN 要标准化，这轮保持离线。") never suppresses it.
		metaAt := offlineTurnMeta.FindStringIndex(clause)
		if metaAt == nil || directiveAt < metaAt[0] || offlineTurnImperative.MatchString(clause) {
			return true
		}
	}
	return false
}

// Permission and intent are different. A short lesson or a factual question
// alone never authorizes sending the learner's question to an external searcher.
// searchPlan also derives the minimal public query instead of forwarding the
// learner's original wording (which may contain private details).
func (s *AppState) webSearchAllowed() bool {
	return s != nil && s.EnableWebSearch && s.Cfg.WebSearchEnabled &&
		!strings.EqualFold(strings.TrimSpace(s.Cfg.WebSearchProvider), "off")
}

// searchPlan returns the public query to send and whether the learner asked for
// an external check that cannot be fulfilled safely or because search is off.
// An empty query with unavailable=false means ordinary local study.
func (s *AppState) searchPlan(question string) (publicQuery string, unavailable bool) {
	plan := grounding.AnalyzePublicQuery(question)
	if !plan.Requested {
		return "", false
	}
	if plan.Refused {
		return "", true
	}
	if !s.webSearchAllowed() {
		return "", true
	}
	if plan.Query == "" {
		return "", true
	}
	return plan.Query, false
}

// shouldSearch keeps the old boolean permission/intent entry point compatible.
func (s *AppState) shouldSearch(question string) bool {
	q, _ := s.searchPlan(question)
	return q != ""
}

// isDemoMockProvider reports whether outbound calls would be handled by the
// built-in offline demo model. Demo mode never performs external web search,
// regardless of the saved search preference.
func isDemoMockProvider(provider llm.Provider) bool {
	_, ok := provider.(*interactiveMockProvider)
	return ok
}
