// Package normalise implements the shared normaliser of DESIGN.md 4.2.
//
// A type string is tokenised (string literals, template literal types,
// numbers, identifiers and keywords, punctuation), parsed with the union and
// intersection grammar of 4.2, and printed back in a canonical form:
//
//  1. whitespace between tokens is canonical; text inside string literals and
//     the literal parts of template literal types is never changed;
//  2. union and intersection members are sorted, recursively, in every type
//     position (intersections with a function, constructor or callable object
//     member, or with object literals that share a member name, keep their
//     order);
//  3. `;` and `,` between object type members are the same separator.
//
// A string the grammar does not cover gets rule 1 only (runs of whitespace
// outside literals collapsed to one space, trimmed). Both sides of a
// comparison go through the same function, so this never makes two different
// strings equal that rule 1 alone would keep apart, other than by rules 2-3.
package normalise

import (
	"errors"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Version is recorded in every result (normaliser_version).
const Version = "2"

// Normalise returns the normal form of a type string.
func Normalise(s string) string {
	out, _ := Parse(s)
	return out
}

// Parse returns the normal form and whether the full grammar applied (false
// means only whitespace was normalised).
func Parse(s string) (string, bool) {
	return parseThrough(s, Separators)
}

// Rule names a stage in the cumulative normalisation used for attribution.
type Rule int

const (
	Whitespace Rule = iota
	MemberOrder
	Separators
)

// MatchRule returns the first stage at which a normalised-only pair agrees.
// The caller must have already checked that full normalisation matches.
func MatchRule(left, right string) Rule {
	for _, rule := range [...]Rule{Whitespace, MemberOrder} {
		l, _ := parseThrough(left, rule)
		r, _ := parseThrough(right, rule)
		if l == r {
			return rule
		}
	}
	return Separators
}

func parseThrough(s string, rule Rule) (out string, ok bool) {
	toks, err := tokenise(s)
	if err {
		return strings.Join(strings.Fields(s), " "), false
	}
	if len(toks) == 0 {
		return "", true
	}
	defer func() {
		if r := recover(); r != nil {
			if _, isParse := r.(parseError); !isParse {
				panic(r)
			}
			out, ok = joinRaw(toks), false
		}
	}()
	p := &parser{toks: toks, rule: rule}
	n := p.typ()
	if p.pos != len(p.toks) {
		p.fail()
	}
	return n.s, true
}

// ---- tokens ----

type kind int

const (
	kPunct kind = iota
	kIdent
	kNum
	kStr
	kTmpl
)

type token struct {
	k     kind
	text  string // raw text; for templates, the canonical text is built from parts
	space bool   // whitespace before it in the input
	// template literal: lits has one more element than subs.
	lits []string
	subs [][]token
}

func isIdentStart(r rune) bool {
	return r == '_' || r == '$' || r == '#' || unicode.IsLetter(r)
}

func isIdentPart(r rune) bool {
	return isIdentStart(r) || unicode.IsDigit(r) || r == '‌' || r == '‍' || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) || unicode.Is(unicode.Pc, r)
}

// tokenise splits s into tokens. err reports an unterminated literal.
func tokenise(s string) ([]token, bool) {
	toks, i, err := tokens(s, 0, false)
	if err || i != len(s) {
		return nil, true
	}
	return toks, false
}

// tokens scans from i. With inSub it stops before an unmatched `}` (the end
// of a template `${...}`).
func tokens(s string, i int, inSub bool) ([]token, int, bool) {
	var out []token
	space := false
	depth := 0
	for i < len(s) {
		r, w := utf8.DecodeRuneInString(s[i:])
		switch {
		case unicode.IsSpace(r):
			space = true
			i += w
			continue
		case r == '"' || r == '\'':
			j := i + 1
			for j < len(s) && s[j] != byte(r) {
				if s[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(s) {
				return nil, i, true
			}
			out = append(out, token{k: kStr, text: s[i : j+1], space: space})
			i = j + 1
		case r == '`':
			t := token{k: kTmpl, space: space}
			j := i + 1
			var lit strings.Builder
			for {
				if j >= len(s) {
					return nil, i, true
				}
				if s[j] == '\\' && j+1 < len(s) {
					lit.WriteString(s[j : j+2])
					j += 2
					continue
				}
				if s[j] == '`' {
					t.lits = append(t.lits, lit.String())
					j++
					break
				}
				if s[j] == '$' && j+1 < len(s) && s[j+1] == '{' {
					t.lits = append(t.lits, lit.String())
					lit.Reset()
					sub, k, err := tokens(s, j+2, true)
					if err || k >= len(s) || s[k] != '}' {
						return nil, i, true
					}
					t.subs = append(t.subs, sub)
					j = k + 1
					continue
				}
				lit.WriteByte(s[j])
				j++
			}
			t.text = s[i:j]
			out = append(out, t)
			i = j
		case unicode.IsDigit(r) || (r == '.' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9'):
			j := i
			for j < len(s) {
				c, cw := utf8.DecodeRuneInString(s[j:])
				if !(isIdentPart(c) || c == '.') {
					break
				}
				j += cw
			}
			out = append(out, token{k: kNum, text: s[i:j], space: space})
			i = j
		case isIdentStart(r):
			j := i + w
			for j < len(s) {
				c, cw := utf8.DecodeRuneInString(s[j:])
				if !isIdentPart(c) {
					break
				}
				j += cw
			}
			out = append(out, token{k: kIdent, text: s[i:j], space: space})
			i = j
		default:
			text := string(r)
			if strings.HasPrefix(s[i:], "=>") {
				text = "=>"
			} else if strings.HasPrefix(s[i:], "...") {
				text = "..."
			}
			if inSub {
				switch text {
				case "{":
					depth++
				case "}":
					if depth == 0 {
						return out, i, false
					}
					depth--
				}
			}
			out = append(out, token{k: kPunct, text: text, space: space})
			i += len(text)
		}
		space = false
	}
	return out, i, false
}

// joinRaw prints tokens with rule 1 only.
func joinRaw(toks []token) string {
	var b strings.Builder
	for i, t := range toks {
		if i > 0 && t.space {
			b.WriteByte(' ')
		}
		if t.k == kTmpl {
			b.WriteByte('`')
			for j, l := range t.lits {
				b.WriteString(l)
				if j < len(t.subs) {
					b.WriteString("${")
					b.WriteString(joinRaw(t.subs[j]))
					b.WriteString("}")
				}
			}
			b.WriteByte('`')
			continue
		}
		b.WriteString(t.text)
	}
	return b.String()
}

// ---- parser ----

type parseError struct{}

type shape int

const (
	sOther     shape = iota
	sFunc            // function or constructor type
	sParenFunc       // parenthesised function or constructor type
	sCallable        // object type literal with a call or construct signature
	sCond            // conditional type (needs parentheses as a union member; kept as printed)
)

type node struct {
	s     string
	shape shape
	names []string // member names of an object type literal (not index or call signatures)
}

type parser struct {
	toks []token
	pos  int
	rule Rule
}

func (p *parser) fail() { panic(parseError{}) }

func (p *parser) peek(off int) *token {
	if p.pos+off < len(p.toks) {
		return &p.toks[p.pos+off]
	}
	return nil
}

func (p *parser) is(off int, text string) bool {
	t := p.peek(off)
	return t != nil && (t.k == kPunct || t.k == kIdent) && t.text == text
}

func (p *parser) isKind(off int, k kind) bool {
	t := p.peek(off)
	return t != nil && t.k == k
}

func (p *parser) eat(text string) bool {
	if p.is(0, text) {
		p.pos++
		return true
	}
	return false
}

func (p *parser) expect(text string) {
	if !p.eat(text) {
		p.fail()
	}
}

func (p *parser) next() *token {
	t := p.peek(0)
	if t == nil {
		p.fail()
	}
	p.pos++
	return t
}

// typ parses a full type position: a conditional type or a union.
func (p *parser) typ() node {
	check := p.union()
	if !p.is(0, "extends") {
		return check
	}
	p.pos++
	ext := p.union()
	p.expect("?")
	t := p.typ()
	p.expect(":")
	f := p.typ()
	return node{s: check.s + " extends " + ext.s + " ? " + t.s + " : " + f.s, shape: sCond}
}

func (p *parser) union() node {
	leading := p.eat("|")
	members := []node{p.intersection()}
	for p.eat("|") {
		members = append(members, p.intersection())
	}
	if p.rule < MemberOrder {
		return node{s: orderedText(members, "|", leading)}
	}
	if len(members) == 1 {
		return members[0]
	}
	sortNodes(members)
	// names carry through so `(A | B) & C` is still checked against C.
	var names []string
	for _, m := range members {
		names = append(names, m.names...)
	}
	return node{s: joinNodes(members, " | "), names: names}
}

func (p *parser) intersection() node {
	leading := p.eat("&")
	members := []node{p.operator()}
	for p.eat("&") {
		members = append(members, p.operator())
	}
	if p.rule < MemberOrder {
		return node{s: orderedText(members, "&", leading)}
	}
	if len(members) == 1 {
		return members[0]
	}
	ordered := false
	seen := map[string]bool{}
	for _, m := range members {
		if m.shape == sFunc || m.shape == sParenFunc || m.shape == sCallable {
			ordered = true
		}
		// Object literals that share a member name: the intersected member
		// can be an overloaded method, so order matters there too.
		own := map[string]bool{}
		for _, n := range m.names {
			if seen[n] && !own[n] {
				ordered = true
			}
			own[n] = true
		}
		for n := range own {
			seen[n] = true
		}
	}
	if !ordered {
		sortNodes(members)
	}
	var all []string
	for n := range seen {
		all = append(all, n)
	}
	// names carry through so a parenthesised intersection can still be
	// checked against its neighbours.
	return node{s: joinNodes(members, " & "), names: all}
}

func sortNodes(ns []node) {
	sort.SliceStable(ns, func(i, j int) bool { return ns[i].s < ns[j].s })
}

func orderedText(ns []node, operator string, leading bool) string {
	if len(ns) == 1 && !leading {
		return ns[0].s
	}
	s := joinNodes(ns, " "+operator+" ")
	if leading {
		s = operator + " " + s
	}
	return s
}

func joinNodes(ns []node, sep string) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = n.s
	}
	return strings.Join(parts, sep)
}

// operator parses a prefix-operator type or a postfix type.
func (p *parser) operator() node {
	if t := p.peek(0); t != nil && t.k == kIdent {
		switch t.text {
		case "keyof", "readonly", "unique":
			// Only an operator when an operand follows.
			if p.startsType(1) {
				p.pos++
				return node{s: t.text + " " + p.operator().s}
			}
		case "infer":
			if p.isKind(1, kIdent) {
				p.pos++
				name := p.next().text
				if p.is(0, "extends") {
					save := p.pos
					p.pos++
					c := p.union()
					if !p.is(0, "?") {
						return node{s: "infer " + name + " extends " + c.s}
					}
					p.pos = save
				}
				return node{s: "infer " + name}
			}
		}
	}
	return p.postfix()
}

// startsType reports whether the token at off can begin a type.
func (p *parser) startsType(off int) bool {
	t := p.peek(off)
	if t == nil {
		return false
	}
	switch t.k {
	case kIdent, kNum, kStr, kTmpl:
		return t.text != "extends" && t.text != "is" && t.text != "as" && t.text != "in"
	}
	switch t.text {
	case "(", "[", "{", "<", "-":
		return true
	}
	return false
}

func (p *parser) postfix() node {
	n := p.primary()
	for p.is(0, "[") {
		p.pos++
		if p.eat("]") {
			n = node{s: n.s + "[]"}
			continue
		}
		idx := p.typ()
		p.expect("]")
		n = node{s: n.s + "[" + idx.s + "]"}
	}
	return n
}

func (p *parser) primary() node {
	t := p.peek(0)
	if t == nil {
		p.fail()
	}
	switch t.k {
	case kStr:
		p.pos++
		return node{s: t.text}
	case kNum:
		p.pos++
		return node{s: t.text}
	case kTmpl:
		p.pos++
		return node{s: p.template(t)}
	}
	switch t.text {
	case "(":
		if p.isParamList() {
			return p.function("")
		}
		p.pos++
		inner := p.typ()
		p.expect(")")
		sh := sOther
		if inner.shape == sFunc {
			sh = sParenFunc
		}
		return node{s: "(" + inner.s + ")", shape: sh, names: inner.names}
	case "<":
		return p.function("")
	case "[":
		return p.tuple()
	case "{":
		return p.object()
	case "-":
		if p.isKind(1, kNum) {
			p.pos += 2
			return node{s: "-" + p.toks[p.pos-1].text}
		}
		p.fail()
	case "new":
		if p.is(1, "(") || p.is(1, "<") {
			p.pos++
			return p.function("new ")
		}
	case "abstract":
		if p.is(1, "new") {
			p.pos += 2
			return p.function("abstract new ")
		}
	case "typeof":
		if p.is(1, "import") && p.is(2, "(") {
			p.pos++
			return node{s: "typeof " + p.primary().s}
		}
		if p.isKind(1, kIdent) {
			p.pos++
			s := "typeof " + p.entity()
			return node{s: s + p.typeArgsOpt()}
		}
	case "import":
		if p.is(1, "(") {
			p.pos++
			p.expect("(")
			arg := p.next()
			if arg.k != kStr {
				p.fail()
			}
			p.expect(")")
			s := "import(" + arg.text + ")"
			for p.is(0, ".") && p.isKind(1, kIdent) {
				p.pos++
				s += "." + p.next().text
			}
			return node{s: s + p.typeArgsOpt()}
		}
	}
	if t.k == kIdent {
		return node{s: p.entity() + p.typeArgsOpt()}
	}
	p.fail()
	return node{}
}

func (p *parser) template(t *token) string {
	var b strings.Builder
	b.WriteByte('`')
	for i, l := range t.lits {
		b.WriteString(l)
		if i < len(t.subs) {
			sub := &parser{toks: t.subs[i], rule: p.rule}
			n := sub.typ()
			if sub.pos != len(sub.toks) {
				p.fail()
			}
			b.WriteString("${" + n.s + "}")
		}
	}
	b.WriteByte('`')
	return b.String()
}

func (p *parser) entity() string {
	t := p.next()
	if t.k != kIdent {
		p.fail()
	}
	s := t.text
	for p.is(0, ".") && p.isKind(1, kIdent) {
		p.pos++
		s += "." + p.next().text
	}
	return s
}

func (p *parser) typeArgsOpt() string {
	if !p.is(0, "<") {
		return ""
	}
	p.pos++
	args := []string{p.typ().s}
	for p.eat(",") {
		args = append(args, p.typ().s)
	}
	p.expect(">")
	return "<" + strings.Join(args, ", ") + ">"
}

// matching returns the index of the bracket closing the one at i.
func (p *parser) matching(i int) int {
	depth := 0
	for j := i; j < len(p.toks); j++ {
		t := p.toks[j]
		if t.k != kPunct {
			continue
		}
		switch t.text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return -1
}

// isParamList reports whether the `(` at the current position starts a
// parameter list, that is, its `)` is followed by `=>`.
func (p *parser) isParamList() bool {
	j := p.matching(p.pos)
	return j >= 0 && j+1 < len(p.toks) && p.toks[j+1].k == kPunct && p.toks[j+1].text == "=>"
}

// function parses `<T>(params) => R` after an optional `new ` prefix.
func (p *parser) function(prefix string) node {
	tps := p.typeParamsOpt()
	params := p.params()
	p.expect("=>")
	return node{s: prefix + tps + params + " => " + p.returnType(), shape: sFunc}
}

func (p *parser) typeParamsOpt() string {
	if !p.is(0, "<") {
		return ""
	}
	p.pos++
	var tps []string
	for {
		var words []string
		for p.isKind(0, kIdent) && !p.is(0, "extends") {
			words = append(words, p.next().text)
		}
		if len(words) == 0 {
			p.fail()
		}
		s := strings.Join(words, " ")
		if p.eat("extends") {
			s += " extends " + p.typ().s
		}
		if p.eat("=") {
			s += " = " + p.typ().s
		}
		tps = append(tps, s)
		if !p.eat(",") {
			break
		}
	}
	p.expect(">")
	return "<" + strings.Join(tps, ", ") + ">"
}

// params parses `(a: A, b?: B, ...c: C)`; names and order are kept.
func (p *parser) params() string {
	p.expect("(")
	var ps []string
	var trailing bool
	for !p.is(0, ")") {
		ps = append(ps, p.param())
		trailing = p.eat(",")
		if !trailing {
			break
		}
	}
	p.expect(")")
	return "(" + p.commaList(ps, trailing) + ")"
}

func (p *parser) param() string {
	s := ""
	if p.eat("...") {
		s = "..."
	}
	switch {
	case p.is(0, "{") || p.is(0, "["):
		// Destructuring pattern: kept as written (rule 1 only).
		j := p.matching(p.pos)
		if j < 0 {
			p.fail()
		}
		s += joinRaw(p.toks[p.pos : j+1])
		p.pos = j + 1
	case p.isKind(0, kIdent):
		s += p.next().text
	default:
		p.fail()
	}
	if p.eat("?") {
		s += "?"
	}
	if p.eat(":") {
		s += ": " + p.typ().s
	}
	return s
}

// returnType parses a return type, with an optional type predicate prefix.
func (p *parser) returnType() string {
	if p.is(0, "asserts") && p.isKind(1, kIdent) && !p.is(1, "is") {
		p.pos++
		name := p.next().text
		if p.eat("is") {
			return "asserts " + name + " is " + p.typ().s
		}
		return "asserts " + name
	}
	if p.isKind(0, kIdent) && p.is(1, "is") {
		name := p.next().text
		p.pos++
		return name + " is " + p.typ().s
	}
	return p.typ().s
}

func (p *parser) tuple() node {
	p.expect("[")
	var els []string
	var trailing bool
	for !p.is(0, "]") {
		s := ""
		if p.eat("...") {
			s = "..."
		}
		if p.isKind(0, kIdent) && (p.is(1, ":") || (p.is(1, "?") && p.is(2, ":"))) {
			s += p.next().text
			if p.eat("?") {
				s += "?"
			}
			p.expect(":")
			s += ": "
		}
		s += p.typ().s
		if p.eat("?") {
			s += "?"
		}
		els = append(els, s)
		trailing = p.eat(",")
		if !trailing {
			break
		}
	}
	p.expect("]")
	return node{s: "[" + p.commaList(els, trailing) + "]"}
}

func (p *parser) commaList(parts []string, trailing bool) string {
	s := strings.Join(parts, ", ")
	if trailing && p.rule < Separators {
		s += ","
	}
	return s
}

func isSep(t *token) bool {
	return t != nil && t.k == kPunct && (t.text == ";" || t.text == ",")
}

func (p *parser) memberSeparator() (text string, present bool) {
	sep := ""
	if isSep(p.peek(0)) {
		sep = p.next().text
	}
	if p.rule >= Separators {
		return ";", sep != ""
	}
	return sep, sep != ""
}

func (p *parser) object() node {
	p.expect("{")
	if n, ok := p.mapped(); ok {
		return n
	}
	var members, names []string
	callable := false
	for !p.is(0, "}") {
		m, name, call := p.member()
		callable = callable || call
		sep, present := p.memberSeparator()
		members = append(members, m+sep)
		if name != "" {
			names = append(names, name)
		}
		if !present {
			break
		}
	}
	p.expect("}")
	if len(members) == 0 {
		return node{s: "{}"}
	}
	sh := sOther
	if callable {
		sh = sCallable
	}
	return node{s: "{ " + strings.Join(members, " ") + " }", shape: sh, names: names}
}

// mapped parses `{ [K in C as N]: T }` after the `{` if it is one.
func (p *parser) mapped() (node, bool) {
	start := p.pos
	mods := ""
	if p.is(0, "+") || p.is(0, "-") {
		mods = p.next().text
	}
	if p.eat("readonly") {
		mods += "readonly "
	}
	if !(p.is(0, "[") && p.isKind(1, kIdent) && p.is(2, "in")) {
		p.pos = start
		return node{}, false
	}
	p.pos++
	k := p.next().text
	p.pos++
	s := "{ " + mods + "[" + k + " in " + p.typ().s
	if p.eat("as") {
		s += " as " + p.typ().s
	}
	p.expect("]")
	if p.is(0, "+") || p.is(0, "-") {
		s += p.next().text
		p.expect("?")
		s += "?"
	} else if p.eat("?") {
		s += "?"
	}
	if p.eat(":") {
		s += ": " + p.typ().s
	}
	sep, _ := p.memberSeparator()
	p.expect("}")
	return node{s: s + sep + " }"}, true
}

// member parses one object type member. name is the member's name (empty
// for call, construct and index signatures); call reports a call or
// construct signature.
func (p *parser) member() (s, name string, call bool) {
	if p.is(0, "(") || p.is(0, "<") {
		return p.signature(""), "", true
	}
	if p.is(0, "new") && (p.is(1, "(") || p.is(1, "<")) {
		p.pos++
		return p.signature("new "), "", true
	}
	prefix := ""
	if p.is(0, "readonly") && p.isMemberName(1) {
		p.pos++
		prefix = "readonly "
	}
	if (p.is(0, "get") || p.is(0, "set")) && p.isMemberName(1) {
		prefix += p.next().text + " "
	}
	if p.is(0, "[") && p.isKind(1, kIdent) && p.is(2, ":") {
		// Index signature.
		p.pos++
		name := p.next().text
		p.pos++
		key := p.typ().s
		p.expect("]")
		p.expect(":")
		return prefix + "[" + name + ": " + key + "]: " + p.typ().s, "", false
	}
	s, name = p.memberName()
	if p.eat("?") {
		s += "?"
	}
	if p.is(0, "(") || p.is(0, "<") {
		return prefix + s + p.signature(""), name, false
	}
	if p.eat(":") {
		return prefix + s + ": " + p.typ().s, name, false
	}
	return prefix + s, name, false
}

// canonicalName maps a member name to the key TypeScript uses for it, so
// `"f"`, `'f'` and `f` (or `1`, `1.0` and `"1"`) count as one name in the
// shared-name check. It is used only for that check, never printed.
func canonicalName(n string) string {
	if len(n) >= 2 && (n[0] == '"' || n[0] == '\'') && n[len(n)-1] == n[0] {
		return unquoteName(n[1:len(n)-1], n[0])
	}
	d := strings.TrimPrefix(n, "-")
	if d == "" || !(d[0] >= '0' && d[0] <= '9' || d[0] == '.') {
		return n // not numeric: identifiers, computed names, inf, _1
	}
	base := 10
	if len(d) > 1 && d[0] == '0' {
		switch {
		case strings.ContainsRune("xXoObB", rune(d[1])):
			base = 0 // use the explicit radix prefix
		case strings.Trim(d, "01234567") == "":
			base = 8 // legacy octal in non-strict JavaScript
		}
	}
	d = strings.ReplaceAll(d, "_", "")
	var f float64
	if base != 10 {
		i, ok := new(big.Int).SetString(d, base)
		if !ok {
			return n
		}
		f, _ = new(big.Float).SetInt(i).Float64()
	} else {
		var err error
		if f, err = strconv.ParseFloat(d, 64); err != nil && !errors.Is(err, strconv.ErrRange) {
			return n
		}
	}
	if n[0] == '-' {
		f = -f
	}
	return jsNumber(f)
}

// unquoteName builds a comparison key in WTF-8: paired surrogates encode
// as one scalar, and lone surrogates keep their own three-byte sequences.
// The parser only prints the original token, so these bytes stay internal.
func unquoteName(s string, quote byte) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	for rest := s; rest != ""; {
		var r rune
		switch {
		case strings.HasPrefix(rest, `\u`):
			var ok bool
			r, rest, ok = unicodeEscape(rest)
			if !ok {
				return s
			}
			if r >= 0xD800 && r <= 0xDBFF && strings.HasPrefix(rest, `\u`) {
				low, tail, ok := unicodeEscape(rest)
				if ok && low >= 0xDC00 && low <= 0xDFFF {
					r, rest = utf16.DecodeRune(r, low), tail
				}
			}
		case strings.HasPrefix(rest, `\'`), strings.HasPrefix(rest, `\"`), strings.HasPrefix(rest, `\/`):
			r, rest = rune(rest[1]), rest[2:]
		case strings.HasPrefix(rest, `\0`) && (len(rest) == 2 || rest[2] < '0' || rest[2] > '9'):
			r, rest = 0, rest[2:]
		default:
			var err error
			r, _, rest, err = strconv.UnquoteChar(rest, quote)
			if err != nil {
				return s
			}
		}
		if utf16.IsSurrogate(r) {
			b.WriteByte(0xE0 | byte(r>>12))
			b.WriteByte(0x80 | byte(r>>6)&0x3F)
			b.WriteByte(0x80 | byte(r)&0x3F)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// unicodeEscape reads a leading \uXXXX or \u{...}, including surrogate values.
func unicodeEscape(s string) (rune, string, bool) {
	s = s[2:]
	digits := 4
	end := 4
	if strings.HasPrefix(s, "{") {
		s = s[1:]
		digits = strings.IndexByte(s, '}')
		end = digits + 1
	}
	if digits < 0 || end > len(s) {
		return 0, "", false
	}
	r, err := strconv.ParseUint(s[:digits], 16, 32)
	return rune(r), s[end:], err == nil && r <= unicode.MaxRune
}

// jsNumber prints f the way JavaScript's Number-to-string does: plain
// decimal for 1e-6 <= |f| < 1e21, exponent form (`1e-7`, `1e+21`) otherwise.
func jsNumber(f float64) string {
	switch {
	case f == 0:
		return "0"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	if a := math.Abs(f); a >= 1e-6 && a < 1e21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	s := strconv.FormatFloat(f, 'e', -1, 64)
	i := strings.IndexByte(s, 'e')
	exp := strings.TrimLeft(s[i+2:], "0")
	return s[:i+2] + exp
}

func (p *parser) isMemberName(off int) bool {
	t := p.peek(off)
	return t != nil && (t.k == kIdent || t.k == kStr || t.k == kNum || (t.k == kPunct && t.text == "["))
}

// memberName returns the name as printed and its canonicalName; a computed
// name is canonicalised with one space between tokens, so `[k]` and `[ k ]`
// are the same name.
func (p *parser) memberName() (raw, canon string) {
	t := p.peek(0)
	if t == nil {
		p.fail()
	}
	switch {
	case t.k == kIdent || t.k == kStr || t.k == kNum:
		p.pos++
		return t.text, canonicalName(t.text)
	case t.k == kPunct && t.text == "[":
		// Computed name: kept as written (rule 1 only).
		j := p.matching(p.pos)
		if j < 0 {
			p.fail()
		}
		toks := p.toks[p.pos : j+1]
		spaced := make([]token, len(toks))
		copy(spaced, toks)
		for i := range spaced {
			spaced[i].space = true
		}
		p.pos = j + 1
		return joinRaw(toks), joinRaw(spaced)
	case t.k == kPunct && t.text == "-" && p.isKind(1, kNum):
		p.pos += 2
		n := "-" + p.toks[p.pos-1].text
		return n, canonicalName(n)
	}
	p.fail()
	return "", ""
}

// signature parses `<T>(params): R` (the return type is optional).
func (p *parser) signature(prefix string) string {
	s := prefix + p.typeParamsOpt() + p.params()
	if p.eat(":") {
		s += ": " + p.returnType()
	}
	return s
}
