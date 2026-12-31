package difyimport

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// 把 Jinja2 模板编译成等价的 JavaScript 代码节点。只认下面实现了的语法，遇到别的就返回错误，
// 由调用方把原文留在草稿里等人改写，不猜。

const jinjaRuntime = `class Float { constructor(v) { this.v = v } valueOf() { return this.v } }
const own = (o, k) => o != null && typeof o === 'object' && Object.prototype.hasOwnProperty.call(o, k)
const get = (o, k) => {
  if (o === undefined) throw new Error('模板引用了未定义的值的 ' + k)
  if (Array.isArray(o) || typeof o === 'string') { const l = [...o]; return typeof k === 'number' ? l[k < 0 ? l.length + k : k] : undefined }
  return own(o, k) ? o[k] : undefined
}
const quote = s => { const q = s.includes("'") && !s.includes('"') ? '"' : "'"; return q + s.replace(/\\/g, '\\\\').replace(/\n/g, '\\n').replace(/\r/g, '\\r').replace(/\t/g, '\\t').split(q).join('\\' + q) + q }
const repr = v => typeof v === 'string' ? quote(v) : Array.isArray(v) ? '[' + v.map(repr).join(', ') + ']'
  : v && typeof v === 'object' && !(v instanceof Float) ? '{' + Object.keys(v).map(k => repr(k) + ': ' + repr(v[k])).join(', ') + '}' : str(v)
const str = v => v === undefined ? '' : v === null ? 'None' : v === true ? 'True' : v === false ? 'False' : typeof v === 'string' ? v
  : v instanceof Float ? (Number.isInteger(v.v) ? v.v.toFixed(1) : String(v.v)) : typeof v === 'object' ? repr(v) : String(v)
const truth = v => v instanceof Float ? v.v !== 0 : Array.isArray(v) ? v.length > 0 : v && typeof v === 'object' ? Object.keys(v).length > 0 : Boolean(v)
const items = v => v === undefined ? [] : Array.isArray(v) ? v : typeof v === 'string' ? [...v] : v && typeof v === 'object' ? Object.keys(v) : (() => { throw new Error('模板里循环的不是数组') })()
const plain = v => v instanceof Float ? v.v : v
const same = (a, b) => { a = plain(a); b = plain(b); if (a === b) return true; if (typeof a === 'boolean') a = +a; if (typeof b === 'boolean') b = +b; if (a === b) return true
  return a && b && typeof a === 'object' && typeof b === 'object' && Array.isArray(a) === Array.isArray(b) && Object.keys(a).length === Object.keys(b).length && Object.keys(a).every(k => own(b, k) && same(a[k], b[k])) }
const order = (a, b) => { a = plain(a); b = plain(b); if (typeof a !== typeof b || typeof a === 'object' || a === undefined) throw new Error('模板里比较的两个值类型不同'); return a < b ? -1 : a > b ? 1 : 0 }
const inside = (a, b) => typeof b === 'string' ? b.includes(a) : Array.isArray(b) ? b.some(x => same(x, a)) : own(b, a)
const add = (a, b) => { if (typeof a !== typeof b && (typeof a === 'string' || typeof b === 'string')) throw new Error('模板里不能把文本和数字相加'); return Array.isArray(a) ? a.concat(b) : typeof a === 'string' ? a + b : num(a, b, plain(a) + plain(b)) }
const num = (a, b, v) => { if (typeof plain(a) !== 'number' || typeof plain(b) !== 'number') throw new Error('模板里参与计算的不是数字'); return a instanceof Float || b instanceof Float ? new Float(v) : v }
const json = v => v === undefined ? (() => { throw new Error('tojson 的值未定义') })() : v instanceof Float ? str(v) : Array.isArray(v) ? '[' + v.map(json).join(', ') + ']'
  : v && typeof v === 'object' ? '{' + Object.keys(v).sort().map(k => json(k) + ': ' + json(v[k])).join(', ') + '}'
  : JSON.stringify(v).replace(/[\u007f-\uffff<>&']/g, c => '\\u' + c.charCodeAt(0).toString(16).padStart(4, '0'))
const parse = (v, d) => { if (v === true || v === false) return +v; const n = typeof plain(v) === 'number' ? plain(v) : /^\s*[-+]?(\d+\.?\d*|\.\d+)(e[-+]?\d+)?\s*$/i.test(str(v)) ? Number(v) : NaN; return Number.isNaN(n) ? d : n }
const F = {
  join: (v, s = '') => items(v).map(str).join(str(s)), length: v => typeof v === 'string' || Array.isArray(v) || v === undefined ? items(v).length : Object.keys(v).length,
  upper: v => str(v).toUpperCase(), lower: v => str(v).toLowerCase(), trim: v => str(v).trim(), string: str, list: v => [...items(v)],
  default: (v, d = '', falsy = false) => v === undefined || (truth(falsy) && !truth(v)) ? d : v, float: (v, d = 0) => new Float(plain(parse(v, d))), int: (v, d = 0) => Math.trunc(parse(v, d)),
  first: v => items(v)[0], last: v => { const l = items(v); return l[l.length - 1] }, replace: (v, a, b) => str(v).split(str(a)).join(str(b)), tojson: json,
}
`

type jinjaPart struct {
	kind byte // t 文本，e 输出，s 语句
	text string
}

var jinjaTag = regexp.MustCompile(`(?s)\{\{([-+]?)(.*?)([-+]?)\}\}|\{%([-+]?)(.*?)([-+]?)%\}|\{#([-+]?).*?([-+]?)#\}`)

// jinjaParts 切开模板，并处理 {%- -%} 去空白。
func jinjaParts(s string) []jinjaPart {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n") // Jinja2 默认去掉结尾的一个换行
	var out []jinjaPart
	last, trim := 0, false
	for _, x := range jinjaTag.FindAllStringSubmatchIndex(s, -1) {
		at := func(i int) string {
			if x[2*i] < 0 {
				return ""
			}
			return s[x[2*i]:x[2*i+1]]
		}
		text := s[last:x[0]]
		if trim {
			text = strings.TrimLeft(text, " \t\n\r")
		}
		if at(1)+at(4)+at(7) == "-" {
			text = strings.TrimRight(text, " \t\n\r")
		}
		out = append(out, jinjaPart{'t', text})
		switch {
		case x[4] >= 0:
			out = append(out, jinjaPart{'e', at(2)})
		case x[10] >= 0:
			out = append(out, jinjaPart{'s', strings.TrimSpace(at(5))})
		}
		trim = at(3)+at(6)+at(8) == "-"
		last = x[1]
	}
	text := s[last:]
	if trim {
		text = strings.TrimLeft(text, " \t\n\r")
	}
	return append(out, jinjaPart{'t', text})
}

var (
	jinjaFor = regexp.MustCompile(`^for\s+([A-Za-z_]\w*)(?:\s*,\s*([A-Za-z_]\w*))?\s+in\s+(.+)$`)
	jinjaSet = regexp.MustCompile(`(?s)^set\s+([A-Za-z_]\w*)\s*=\s*(.+)$`)
)

// jinjaJS 返回代码节点的源码，结果字段是 text。
func jinjaJS(template string) (string, error) {
	var out strings.Builder
	out.WriteString(jinjaRuntime + "let text = ''\nlet S = Object.assign(Object.create(null), inputs)\n")
	var open []string
	for _, p := range jinjaParts(template) {
		if p.kind == 't' {
			if strings.Contains(p.text, "{{") || strings.Contains(p.text, "{%") || strings.Contains(p.text, "{#") {
				return "", errors.New("模板标记没有闭合")
			}
			if p.text != "" {
				out.WriteString("text += " + jsText(p.text) + "\n")
			}
			continue
		}
		if p.kind == 'e' {
			e, err := jinjaExpr(p.text)
			if err != nil {
				return "", err
			}
			out.WriteString("text += str(" + e + ")\n")
			continue
		}
		word, rest, _ := strings.Cut(p.text, " ")
		top := ""
		if len(open) > 0 {
			top = open[len(open)-1]
		}
		switch word {
		case "for":
			x := jinjaFor.FindStringSubmatch(p.text)
			if x == nil || strings.Contains(p.text, " recursive") {
				return "", fmt.Errorf("不支持的循环 %q", p.text)
			}
			e, err := jinjaExpr(x[3])
			if err != nil {
				return "", err
			}
			bind := "S." + x[1] + " = item"
			if x[2] != "" {
				bind = "S." + x[1] + " = item[0]; S." + x[2] + " = item[1]"
			}
			out.WriteString("items(" + e + ").forEach((item, i, all) => { const up = S; S = Object.create(up); " + bind +
				"; S.loop = { index: i + 1, index0: i, first: i === 0, last: i === all.length - 1, length: all.length, revindex: all.length - i, revindex0: all.length - i - 1 }\n")
			open = append(open, "for")
		case "endfor":
			if top != "for" {
				return "", errors.New("多余的 endfor")
			}
			out.WriteString("S = up })\n")
			open = open[:len(open)-1]
		case "if", "elif":
			e, err := jinjaExpr(rest)
			if err != nil {
				return "", err
			}
			if word == "if" {
				open = append(open, "if")
				out.WriteString("if (truth(" + e + ")) {\n")
			} else if top == "if" {
				out.WriteString("} else if (truth(" + e + ")) {\n")
			} else {
				return "", errors.New("多余的 elif")
			}
		case "else":
			if top != "if" {
				return "", errors.New("不支持循环里的 else")
			}
			open[len(open)-1] = "else"
			out.WriteString("} else {\n")
		case "endif":
			if top != "if" && top != "else" {
				return "", errors.New("多余的 endif")
			}
			out.WriteString("}\n")
			open = open[:len(open)-1]
		case "set":
			x := jinjaSet.FindStringSubmatch(p.text)
			if x == nil {
				return "", fmt.Errorf("不支持的赋值 %q", p.text)
			}
			e, err := jinjaExpr(x[2])
			if err != nil {
				return "", err
			}
			out.WriteString("S." + x[1] + " = " + e + "\n")
		default:
			return "", fmt.Errorf("不支持的语句 %q", word)
		}
	}
	if len(open) > 0 {
		return "", errors.New("模板里有没结束的循环或判断")
	}
	return out.String() + "return { text }", nil
}

func jsText(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

var jinjaToken = regexp.MustCompile(`^(?:\s+|(\d+\.\d+|\d+)|([A-Za-z_]\w*)|("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*')|(==|!=|<=|>=|//|\*\*|[-+*/%~<>|.,()\[\]:]))`)

type jinjaParser struct {
	toks []jinjaTok
	i    int
	err  error
}

type jinjaTok struct {
	kind byte // n 数字，w 单词，s 字符串，o 符号
	text string
}

func jinjaExpr(s string) (string, error) {
	p := &jinjaParser{}
	for s != "" {
		x := jinjaToken.FindStringSubmatch(s)
		if x == nil {
			return "", fmt.Errorf("看不懂的表达式 %q", s)
		}
		for i, kind := range []byte("nwso") {
			if x[i+1] != "" {
				p.toks = append(p.toks, jinjaTok{kind, x[i+1]})
			}
		}
		s = s[len(x[0]):]
	}
	out := p.ternary()
	if p.err == nil && p.i < len(p.toks) {
		p.fail("多余的 %q", p.toks[p.i].text)
	}
	return out, p.err
}

func (p *jinjaParser) fail(format string, args ...any) string {
	if p.err == nil {
		p.err = fmt.Errorf("不支持的表达式："+format, args...)
	}
	return ""
}

func (p *jinjaParser) peek() jinjaTok {
	if p.i < len(p.toks) {
		return p.toks[p.i]
	}
	return jinjaTok{}
}

func (p *jinjaParser) take(texts ...string) string {
	t := p.peek()
	for _, s := range texts {
		if t.text == s && t.kind != 's' {
			p.i++
			return s
		}
	}
	return ""
}

func (p *jinjaParser) want(s string) {
	if p.take(s) == "" {
		p.fail("缺少 %q", s)
	}
}

func (p *jinjaParser) ternary() string {
	v := p.or()
	if p.take("if") == "" {
		return v
	}
	cond, other := p.or(), "undefined"
	if p.take("else") != "" {
		other = p.ternary()
	}
	return "(truth(" + cond + ") ? " + v + " : " + other + ")"
}

func (p *jinjaParser) or() string {
	v := p.and()
	for p.take("or") != "" {
		v = "(a => truth(a) ? a : " + p.and() + ")(" + v + ")"
	}
	return v
}

func (p *jinjaParser) and() string {
	v := p.not()
	for p.take("and") != "" {
		v = "(a => truth(a) ? " + p.not() + " : a)(" + v + ")"
	}
	return v
}

func (p *jinjaParser) not() string {
	if p.take("not") != "" {
		return "!truth(" + p.not() + ")"
	}
	v := p.concat()
	op := p.take("==", "!=", "<=", ">=", "<", ">", "in", "not")
	if op == "" {
		return v
	}
	if op == "not" {
		p.want("in")
		return "!inside(" + v + ", " + p.concat() + ")"
	}
	right := p.concat()
	if t := p.peek().text; p.peek().kind == 'o' && strings.Contains("== != <= >= < >", t) && t != "" {
		return p.fail("连续比较")
	}
	switch op {
	case "==":
		return "same(" + v + ", " + right + ")"
	case "!=":
		return "!same(" + v + ", " + right + ")"
	case "in":
		return "inside(" + v + ", " + right + ")"
	}
	return "(order(" + v + ", " + right + ") " + op + " 0)"
}

func (p *jinjaParser) concat() string {
	v := p.sum()
	for p.take("~") != "" {
		v = "(str(" + v + ") + str(" + p.sum() + "))"
	}
	return v
}

func (p *jinjaParser) sum() string {
	v := p.product()
	for {
		switch p.take("+", "-") {
		case "+":
			v = "add(" + v + ", " + p.product() + ")"
		case "-":
			v = "((a, b) => num(a, b, a - b))(" + v + ", " + p.product() + ")"
		default:
			return v
		}
	}
}

func (p *jinjaParser) product() string {
	v := p.unary()
	for {
		switch p.take("*", "/", "//", "%", "**") {
		case "*":
			v = "((a, b) => num(a, b, a * b))(" + v + ", " + p.unary() + ")"
		case "/":
			v = "((a, b) => { if (+b === 0) throw new Error('模板里除以了 0'); return new Float(+num(a, b, a / b)) })(" + v + ", " + p.unary() + ")"
		case "":
			return v
		default:
			return p.fail("运算符")
		}
	}
}

func (p *jinjaParser) unary() string {
	if p.take("-") != "" {
		return "(a => num(a, a, -a))(" + p.unary() + ")"
	}
	v := p.primary()
	for p.err == nil {
		switch p.take(".", "[", "|", "is") {
		case ".":
			t := p.peek()
			if t.kind != 'w' {
				return p.fail("取字段")
			}
			p.i++
			v = "get(" + v + ", " + jsText(t.text) + ")"
		case "[":
			v = "get(" + v + ", " + p.ternary() + ")"
			p.want("]")
		case "|":
			v = p.filter(v)
		case "is":
			v = p.test(v)
		default:
			if p.peek().text == "(" && p.peek().kind == 'o' {
				return p.fail("调用函数或方法")
			}
			return v
		}
	}
	return v
}

var jinjaFilters = map[string]int{"join": 1, "length": 0, "upper": 0, "lower": 0, "trim": 0, "string": 0, "list": 0, "default": 2, "float": 1, "int": 1, "first": 0, "last": 0, "replace": 2, "tojson": 0}

func (p *jinjaParser) filter(v string) string {
	name := p.peek().text
	p.i++
	name = first(map[string]string{"d": "default", "count": "length"}[name], name)
	limit, ok := jinjaFilters[name]
	if !ok {
		return p.fail("过滤器 %s", name)
	}
	args := v
	n := 0
	if p.take("(") != "" {
		for p.take(")") == "" && p.err == nil {
			if n++; n > 1 {
				p.want(",")
			}
			args += ", " + p.ternary()
		}
	}
	if n > limit || name == "replace" && n != 2 {
		return p.fail("过滤器 %s 的参数", name)
	}
	return "F." + name + "(" + args + ")"
}

func (p *jinjaParser) test(v string) string {
	not := ""
	if p.take("not") != "" {
		not = "!"
	}
	switch p.take("defined", "undefined", "none", "string", "number") {
	case "defined":
		return not + "(" + v + " !== undefined)"
	case "undefined":
		return not + "(" + v + " === undefined)"
	case "none":
		return not + "(" + v + " === null)"
	case "string":
		return not + "(typeof " + v + " === 'string')"
	case "number":
		return not + "(typeof plain(" + v + ") === 'number')"
	}
	return p.fail("is 判断")
}

func (p *jinjaParser) primary() string {
	t := p.peek()
	p.i++
	switch t.kind {
	case 'n':
		if strings.Contains(t.text, ".") {
			return "new Float(" + t.text + ")"
		}
		return strings.TrimLeft(t.text[:len(t.text)-1], "0") + t.text[len(t.text)-1:]
	case 's':
		body := t.text[1 : len(t.text)-1]
		var out strings.Builder
		for i := 0; i < len(body); i++ {
			if body[i] != '\\' {
				out.WriteByte(body[i])
				continue
			}
			i++
			c, ok := map[byte]byte{'n': '\n', 't': '\t', 'r': '\r', '\\': '\\', '\'': '\'', '"': '"'}[body[i]]
			if !ok {
				return p.fail("转义 \\%c", body[i])
			}
			out.WriteByte(c)
		}
		return jsText(out.String())
	case 'w':
		switch t.text {
		case "true", "True":
			return "true"
		case "false", "False":
			return "false"
		case "none", "None":
			return "null"
		case "and", "or", "not", "in", "is", "if", "else":
			return p.fail("%s 的位置", t.text)
		}
		return "S." + t.text
	case 'o':
		switch t.text {
		case "(":
			v := p.ternary()
			p.want(")")
			return "(" + v + ")"
		case "[":
			list := []string{}
			for p.take("]") == "" && p.err == nil {
				if len(list) > 0 {
					p.want(",")
				}
				list = append(list, p.ternary())
			}
			return "[" + strings.Join(list, ", ") + "]"
		}
	}
	return p.fail("%q", t.text)
}
