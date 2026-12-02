// Adapted from narrafork-unified-gateway internal/antigravity/agcore/thinking_tags.go.
// Source revision: 73149a380d95143181cb466bd6114fe8fd919105.
// Only the independent IDE protocol dependency closure is retained.

package antigravityide

import (
	"regexp"
	"strings"
)

// leakedThinkingTagRe 匹配正文里以 <thinking>...</thinking> 或 <thought>...</thought>
// 形式泄漏的思考块（大小写不敏感，跨行）。闭合标签必须存在才剥离，避免误伤半截标签。
var leakedThinkingTagRe = regexp.MustCompile(`(?is)<(thinking|thought)>.*?</(thinking|thought)>`)

// StripLeakedThinkingTags 从正文中剥离 <thinking>/<thought> 标签块，返回被剥离的思考内容
// （合并，供放入 thinking 块）与清理后的正文。未命中任何标签块时 stripped 为空、body 原样
// 返回。仅剥离「成对闭合」的标签块；标签内文本作为思考提取；清理后收敛残留空白。
func StripLeakedThinkingTags(text string) (stripped string, body string) {
	locs := leakedThinkingTagRe.FindAllString(text, -1)
	if len(locs) == 0 {
		return "", text
	}
	var thoughts []string
	for _, block := range locs {
		t := block
		if i := strings.IndexByte(t, '>'); i >= 0 {
			t = t[i+1:]
		}
		if i := strings.LastIndex(t, "</"); i >= 0 {
			t = t[:i]
		}
		if s := strings.TrimSpace(t); s != "" {
			thoughts = append(thoughts, s)
		}
	}
	cleaned := strings.TrimSpace(leakedThinkingTagRe.ReplaceAllString(text, ""))
	return strings.Join(thoughts, "\n\n"), cleaned
}

// thinkingTagTokens 是需要识别的开/闭标签（小写）。
var thinkingTagTokens = []string{"<thinking>", "</thinking>", "<thought>", "</thought>"}

// couldBePartialThinkingTag 报告 s 是否可能是某个思考标签的前缀（用于流式跨 chunk 缓冲判断）。
func couldBePartialThinkingTag(s string) bool {
	if s == "" {
		return false
	}
	ls := strings.ToLower(s)
	for _, tok := range thinkingTagTokens {
		if strings.HasPrefix(tok, ls) {
			return true
		}
	}
	return false
}

// ThinkingTagScanner 是流式场景下的 <thinking>/<thought> 标签过滤状态机：增量喂入上游正文，
// 按标签把内容拆分为「正文」与「思考」两路输出；跨 chunk 截断的半截标签缓冲到下次。
// 大小写不敏感；标签本身不计入任何一路输出。
type ThinkingTagScanner struct {
	pending    string // 缓冲可能被 chunk 边界截断的疑似标签前缀
	inThinking bool   // 当前是否处于未闭合的思考标签块内
}

// Scan 处理一段增量文本，返回应输出到正文的部分与应归入思考的部分。
func (s *ThinkingTagScanner) Scan(text string) (body string, reasoning string) {
	buf := s.pending + text
	s.pending = ""
	var bodyB, reaB strings.Builder

	for len(buf) > 0 {
		idx := strings.IndexByte(buf, '<')
		if idx < 0 {
			if s.inThinking {
				reaB.WriteString(buf)
			} else {
				bodyB.WriteString(buf)
			}
			buf = ""
			break
		}
		if idx > 0 {
			seg := buf[:idx]
			if s.inThinking {
				reaB.WriteString(seg)
			} else {
				bodyB.WriteString(seg)
			}
			buf = buf[idx:]
		}
		lower := strings.ToLower(buf)
		matched := false
		for _, tok := range thinkingTagTokens {
			if strings.HasPrefix(lower, tok) {
				switch tok {
				case "<thinking>", "<thought>":
					s.inThinking = true
				case "</thinking>", "</thought>":
					s.inThinking = false
				}
				buf = buf[len(tok):]
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		if couldBePartialThinkingTag(buf) {
			s.pending = buf
			buf = ""
			break
		}
		if s.inThinking {
			reaB.WriteByte('<')
		} else {
			bodyB.WriteByte('<')
		}
		buf = buf[1:]
	}
	return bodyB.String(), reaB.String()
}

// Flush 返回流结束时残留在缓冲里的内容（半截标签最终未闭合，视为普通文本），
// 以及此刻是否仍在思考块内（决定残留归正文还是归思考）。调用后清空缓冲。
func (s *ThinkingTagScanner) Flush() (pending string, inThinking bool) {
	pending = s.pending
	inThinking = s.inThinking
	s.pending = ""
	return
}
