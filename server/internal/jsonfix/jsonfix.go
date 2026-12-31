// Package jsonfix 修补大模型写坏的 JSON：前后夹着说明文字、单引号、缺引号、多余或缺少的逗号、
// 注释、没写完就断掉。每一步都会前进，任何输入都在线性时间内结束。
package jsonfix

import (
	"encoding/json"
	"math/big"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxDepth = 200

// Fix 返回修好的 JSON 文本，字段顺序不变。text 里没有对象或数组时返回 false。
func Fix(text string) (string, bool) {
	text = strings.TrimPrefix(text, "\uFEFF")
	if trimmed := strings.TrimSpace(text); json.Valid([]byte(trimmed)) {
		return trimmed, true
	}
	// 说明文字里可能先出现无关的括号，所以取能解析出最多内容的那一段。
	best := ""
	for at, tries := 0, 0; at < len(text) && tries < 20; tries++ {
		i := strings.IndexAny(text[at:], "{[")
		if i < 0 {
			break
		}
		p := &parser{s: text, i: at + i}
		p.value(0)
		if out := p.out.String(); len(out) > len(best) && json.Valid([]byte(out)) {
			best = out
		}
		at = max(p.i, at+i+1)
	}
	return best, best != ""
}

type parser struct {
	s   string
	i   int
	out strings.Builder
}

func (p *parser) peek() byte {
	if p.i < len(p.s) {
		return p.s[p.i]
	}
	return 0
}

// space 跳过空白和注释。
func (p *parser) space() {
	for p.i < len(p.s) {
		r, n := utf8.DecodeRuneInString(p.s[p.i:])
		rest := p.s[p.i:]
		switch {
		case unicode.IsSpace(r):
			p.i += n
		case strings.HasPrefix(rest, "//") || r == '#':
			if end := strings.IndexByte(rest, '\n'); end >= 0 {
				p.i += end
			} else {
				p.i = len(p.s)
			}
		case strings.HasPrefix(rest, "/*"):
			if end := strings.Index(rest[2:], "*/"); end >= 0 {
				p.i += end + 4
			} else {
				p.i = len(p.s)
			}
		default:
			return
		}
	}
}

func (p *parser) value(depth int) {
	p.space()
	if depth > maxDepth {
		p.i = len(p.s)
		p.out.WriteString("null")
		return
	}
	switch c := p.peek(); {
	case c == '{':
		p.object(depth)
	case c == '[':
		p.array(depth)
	case quote(p.s[p.i:]) != "":
		p.text()
	default:
		p.bare()
	}
}

func (p *parser) object(depth int) {
	p.i++
	p.out.WriteByte('{')
	for n := 0; ; {
		p.space()
		switch c := p.peek(); c {
		case 0, ']': // 断掉了，或者外层数组先结束
			p.out.WriteByte('}')
			return
		case '}':
			p.i++
			p.out.WriteByte('}')
			return
		case ',', ':':
			p.i++
			continue
		}
		if n++; n > 1 {
			p.out.WriteString(", ")
		}
		if quote(p.s[p.i:]) != "" {
			p.text()
		} else {
			start := p.i
			for p.i < len(p.s) && !strings.ContainsRune(":,{}[]\n", rune(p.s[p.i])) {
				p.i++
			}
			if p.i == start {
				p.i++ // 键的位置上是括号，跳过
			}
			p.write(strings.TrimSpace(p.s[start:p.i]))
		}
		p.out.WriteString(": ")
		p.space()
		if p.peek() == ':' {
			p.i++
			p.space()
		}
		if c := p.peek(); c == 0 || c == ',' || c == '}' {
			p.out.WriteString("null")
			continue
		}
		p.value(depth + 1)
	}
}

func (p *parser) array(depth int) {
	p.i++
	p.out.WriteByte('[')
	for n := 0; ; {
		p.space()
		switch c := p.peek(); c {
		case 0, '}':
			p.out.WriteByte(']')
			return
		case ']':
			p.i++
			p.out.WriteByte(']')
			return
		case ',', ':':
			p.i++
			continue
		}
		if n++; n > 1 {
			p.out.WriteString(", ")
		}
		p.value(depth + 1)
	}
}

var quotes = map[string]string{`"`: `"`, `'`: `'`, "“": "”", "‘": "’"}

func quote(s string) string {
	for open := range quotes {
		if strings.HasPrefix(s, open) {
			return open
		}
	}
	return ""
}

// text 读一个字符串。字符串里没转义的引号按后面跟的是不是分隔符来判断。
func (p *parser) text() {
	open := quote(p.s[p.i:])
	end := quotes[open]
	p.i += len(open)
	var b strings.Builder
	for p.i < len(p.s) {
		if p.s[p.i] == '\\' && p.i+1 < len(p.s) {
			p.escape(&b)
			continue
		}
		if strings.HasPrefix(p.s[p.i:], end) && p.closes(p.i+len(end)) {
			p.i += len(end)
			break
		}
		b.WriteByte(p.s[p.i])
		p.i++
	}
	p.write(b.String())
}

// closes 判断引号后面像不像字符串已经结束。只往后看有限的空白，保证总时间是线性的。
func (p *parser) closes(i int) bool {
	for n := 0; i < len(p.s) && n < 200; n++ {
		switch c := p.s[i]; c {
		case ' ', '\t', '\r':
			i++
		case '\n', ',', ':', '}', ']', '/', '#':
			return true
		default:
			return n > 0 && p.key(i) // 漏了逗号，后面直接是下一个键
		}
	}
	return true
}

// key 判断 i 处是不是「"键":」。
func (p *parser) key(i int) bool {
	return nextKey.MatchString(p.s[i:min(len(p.s), i+120)])
}

func (p *parser) escape(b *strings.Builder) {
	c := p.s[p.i+1]
	if c == 'u' && p.i+6 <= len(p.s) {
		n := 6
		if p.i+12 <= len(p.s) && surrogate.MatchString(p.s[p.i:p.i+12]) {
			n = 12 // 代理对要一起解码
		}
		for ; n >= 6; n -= 6 {
			var s string
			if json.Unmarshal([]byte(`"`+p.s[p.i:p.i+n]+`"`), &s) == nil {
				b.WriteString(s)
				p.i += n
				return
			}
		}
	}
	p.i += 2
	if i := strings.IndexByte("nrtbf", c); i >= 0 {
		b.WriteByte("\n\r\t\b\f"[i])
		return
	}
	if !strings.ContainsRune(`"'\/`, rune(c)) {
		b.WriteByte('\\')
	}
	b.WriteByte(c)
}

var (
	surrogate = regexp.MustCompile(`^\\u[dD][89abAB][0-9a-fA-F]{2}\\u[dD][c-fC-F][0-9a-fA-F]{2}$`)
	nextKey   = regexp.MustCompile(`^(?:"[^"\n]{1,60}"|'[^'\n]{1,60}')\s*:`)
)

var number = regexp.MustCompile(`^[-+]?(\d+(\.\d*)?|\.\d+)([eE][-+]?\d+)?$`)

// bare 读没加引号的值：数字、布尔、空值，其余当作文字。
func (p *parser) bare() {
	start := p.i
	for p.i < len(p.s) && !strings.ContainsRune(",}]\n", rune(p.s[p.i])) && !(p.s[p.i] == ' ' && p.key(p.i+1)) {
		p.i++
	}
	word := strings.TrimSpace(p.s[start:p.i])
	if i := strings.Index(word, "//"); i > 0 && word[i-1] == ' ' {
		word = strings.TrimSpace(word[:i])
	}
	switch strings.ToLower(word) {
	case "true", "false":
		p.out.WriteString(strings.ToLower(word))
	case "null", "none", "nan", "undefined", "":
		p.out.WriteString("null")
	default:
		if json.Valid([]byte(word)) {
			p.out.WriteString(word)
		} else if f, ok := new(big.Float).SetString(word); ok && number.MatchString(word) {
			p.out.WriteString(f.Text('g', -1))
		} else {
			p.write(word)
		}
	}
}

func (p *parser) write(s string) {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(strings.ToValidUTF8(s, "\uFFFD"))
	p.out.WriteString(strings.TrimSuffix(b.String(), "\n"))
}
