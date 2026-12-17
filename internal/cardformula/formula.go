// Package cardformula parses the restricted arithmetic an administrator writes for a home card
// item (ADR 0052 section 4): field keys, `live`, decimal literals, + - * /, unary minus,
// parentheses and abs/min/max/round. A formula is parsed into a tree and evaluated by walking it;
// nothing is ever executed as code.
//
// The browser evaluates formulas (only it has the live price); this package validates them on save
// and derives their references. web/src/lib/cardFormula.ts is the other implementation, and both
// run web/src/lib/cardFormulaCases.json, so they cannot disagree on what a formula means.
package cardformula

import (
	"fmt"
	"math"
	"strconv"
	"unicode/utf8"
)

// Limits. Generous for anything a card can show, small enough that no formula is expensive.
const (
	MaxLen   = 200 // runes
	maxDepth = 32  // nesting of parentheses, calls and unary minus
)

// Live is the reserved operand for the card's live price.
const Live = "live"

// Field types, as the report field dictionary names them.
const (
	TypePrice  = "price"
	TypeRatio  = "ratio"
	TypeNumber = "number"
	TypeText   = "text"
	TypeEnum   = "enum"
	TypeDate   = "date"
)

// IsTextType reports whether a field of this type may only stand alone in a formula.
func IsTextType(t string) bool { return t == TypeText || t == TypeEnum || t == TypeDate }

// Error is a refusal with a stable code (shared with the TypeScript parser) and the rune offset it
// points at.
type Error struct {
	Code string
	Pos  int
	Msg  string
}

func (e *Error) Error() string { return fmt.Sprintf("%s at %d: %s", e.Code, e.Pos, e.Msg) }

// Error codes.
const (
	ErrEmpty            = "empty"
	ErrTooLong          = "too_long"
	ErrTooDeep          = "too_deep"
	ErrSyntax           = "syntax"
	ErrUnknownKey       = "unknown_key"
	ErrUnknownFunction  = "unknown_function"
	ErrArity            = "arity"
	ErrTextInArithmetic = "text_in_arithmetic"
)

// arity: the minimum and maximum argument counts (-1 = unbounded).
var functions = map[string][2]int{
	"abs":   {1, 1},
	"min":   {2, -1},
	"max":   {2, -1},
	"round": {1, 2},
}

type node struct {
	kind string // num, ref, neg, op, fn
	num  float64
	key  string
	op   byte
	fn   string
	args []*node
	pos  int
}

// Formula is a parsed, validated formula.
type Formula struct {
	root *node
	// Refs are the keys the formula reads, in first-appearance order, `live` included.
	Refs []string
	// Text is true when the formula is a single text, enum or date field, shown as is.
	Text bool
}

// Value is an operand or a result: a number, or the string of a text-like field.
type Value struct {
	Num   float64
	Str   string
	IsNum bool
}

type token struct {
	kind string // num, id, op (one of + - * / ( ) ,), end
	text string
	num  float64
	pos  int
}

func tokenize(src []rune) ([]token, *Error) {
	var out []token
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t':
			i++
		case c >= '0' && c <= '9':
			start := i
			for i < len(src) && src[i] >= '0' && src[i] <= '9' {
				i++
			}
			if i < len(src) && src[i] == '.' {
				i++
				if i >= len(src) || src[i] < '0' || src[i] > '9' {
					return nil, &Error{ErrSyntax, start, "a number needs digits after its decimal point"}
				}
				for i < len(src) && src[i] >= '0' && src[i] <= '9' {
					i++
				}
			}
			n, err := strconv.ParseFloat(string(src[start:i]), 64)
			if err != nil {
				return nil, &Error{ErrSyntax, start, "not a number"}
			}
			out = append(out, token{kind: "num", num: n, pos: start})
		case c >= 'a' && c <= 'z' || c == '_':
			start := i
			for i < len(src) && (src[i] >= 'a' && src[i] <= 'z' || src[i] >= '0' && src[i] <= '9' || src[i] == '_') {
				i++
			}
			out = append(out, token{kind: "id", text: string(src[start:i]), pos: start})
		case c == '+' || c == '-' || c == '*' || c == '/' || c == '(' || c == ')' || c == ',':
			out = append(out, token{kind: "op", text: string(c), pos: i})
			i++
		default:
			return nil, &Error{ErrSyntax, i, fmt.Sprintf("unexpected %q", string(c))}
		}
	}
	return append(out, token{kind: "end", pos: len(src)}), nil
}

type parser struct {
	toks  []token
	k     int
	types map[string]string
	depth int
}

func (p *parser) peek() token { return p.toks[p.k] }

func (p *parser) isOp(s string) bool { t := p.peek(); return t.kind == "op" && t.text == s }

func (p *parser) enter(pos int) *Error {
	p.depth++
	if p.depth > maxDepth {
		return &Error{ErrTooDeep, 0, "the formula nests too deeply"}
	}
	return nil
}

func (p *parser) expr() (*node, *Error) {
	a, err := p.term()
	if err != nil {
		return nil, err
	}
	for p.isOp("+") || p.isOp("-") {
		t := p.toks[p.k]
		p.k++
		b, err := p.term()
		if err != nil {
			return nil, err
		}
		a = &node{kind: "op", op: t.text[0], args: []*node{a, b}, pos: t.pos}
	}
	return a, nil
}

func (p *parser) term() (*node, *Error) {
	a, err := p.unary()
	if err != nil {
		return nil, err
	}
	for p.isOp("*") || p.isOp("/") {
		t := p.toks[p.k]
		p.k++
		b, err := p.unary()
		if err != nil {
			return nil, err
		}
		a = &node{kind: "op", op: t.text[0], args: []*node{a, b}, pos: t.pos}
	}
	return a, nil
}

func (p *parser) unary() (*node, *Error) {
	if p.isOp("-") {
		t := p.toks[p.k]
		p.k++
		if err := p.enter(t.pos); err != nil {
			return nil, err
		}
		a, err := p.unary()
		p.depth--
		if err != nil {
			return nil, err
		}
		return &node{kind: "neg", args: []*node{a}, pos: t.pos}, nil
	}
	return p.primary()
}

func (p *parser) primary() (*node, *Error) {
	t := p.peek()
	switch {
	case t.kind == "num":
		p.k++
		return &node{kind: "num", num: t.num, pos: t.pos}, nil
	case t.kind == "op" && t.text == "(":
		p.k++
		if err := p.enter(t.pos); err != nil {
			return nil, err
		}
		e, err := p.expr()
		p.depth--
		if err != nil {
			return nil, err
		}
		if !p.isOp(")") {
			return nil, &Error{ErrSyntax, p.peek().pos, "a closing parenthesis is missing"}
		}
		p.k++
		return e, nil
	case t.kind == "id":
		p.k++
		if p.isOp("(") {
			ar, ok := functions[t.text]
			if !ok {
				return nil, &Error{ErrUnknownFunction, t.pos, fmt.Sprintf("there is no function %s()", t.text)}
			}
			p.k++
			if err := p.enter(t.pos); err != nil {
				return nil, err
			}
			var args []*node
			for {
				a, err := p.expr()
				if err != nil {
					return nil, err
				}
				args = append(args, a)
				if !p.isOp(",") {
					break
				}
				p.k++
			}
			p.depth--
			if !p.isOp(")") {
				return nil, &Error{ErrSyntax, p.peek().pos, "a closing parenthesis is missing"}
			}
			p.k++
			if len(args) < ar[0] || ar[1] >= 0 && len(args) > ar[1] {
				return nil, &Error{ErrArity, t.pos, fmt.Sprintf("%s() takes a different number of arguments", t.text)}
			}
			return &node{kind: "fn", fn: t.text, args: args, pos: t.pos}, nil
		}
		if t.text != Live {
			if _, ok := p.types[t.text]; !ok {
				return nil, &Error{ErrUnknownKey, t.pos, fmt.Sprintf("there is no field with the key %s", t.text)}
			}
		}
		return &node{kind: "ref", key: t.text, pos: t.pos}, nil
	}
	if t.kind == "end" {
		return nil, &Error{ErrSyntax, t.pos, "the formula ends too early"}
	}
	return nil, &Error{ErrSyntax, t.pos, fmt.Sprintf("unexpected %q", t.text)}
}

// Parse validates src against a field dictionary (key -> type).
func Parse(src string, types map[string]string) (*Formula, *Error) {
	runes := []rune(src)
	if utf8.RuneCountInString(src) > MaxLen {
		return nil, &Error{ErrTooLong, 0, fmt.Sprintf("a formula is at most %d characters", MaxLen)}
	}
	allBlank := true
	for _, r := range runes {
		if r != ' ' && r != '\t' {
			allBlank = false
			break
		}
	}
	if allBlank {
		return nil, &Error{ErrEmpty, 0, "the formula is empty"}
	}
	toks, err := tokenize(runes)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks, types: types}
	root, err := p.expr()
	if err != nil {
		return nil, err
	}
	if t := p.peek(); t.kind != "end" {
		return nil, &Error{ErrSyntax, t.pos, fmt.Sprintf("unexpected %q", t.text+numText(t))}
	}
	f := &Formula{root: root}
	seen := map[string]bool{}
	var textAt *node
	var walk func(n *node)
	walk = func(n *node) {
		if n.kind == "ref" {
			if !seen[n.key] {
				seen[n.key] = true
				f.Refs = append(f.Refs, n.key)
			}
			if n.key != Live && IsTextType(types[n.key]) && textAt == nil {
				textAt = n
			}
		}
		for _, a := range n.args {
			walk(a)
		}
	}
	walk(root)
	if textAt != nil {
		if root.kind != "ref" {
			return nil, &Error{ErrTextInArithmetic, textAt.pos, fmt.Sprintf("%s is %s and cannot be calculated with", textAt.key, types[textAt.key])}
		}
		f.Text = true
	}
	return f, nil
}

func numText(t token) string {
	if t.kind == "num" {
		return strconv.FormatFloat(t.num, 'f', -1, 64)
	}
	return ""
}

// Eval computes the formula. ok is false when an operand is missing or a division is by zero;
// the card then shows no value.
func (f *Formula) Eval(env map[string]Value) (Value, bool) {
	if f.Text {
		v, ok := env[f.root.key]
		if !ok || v.IsNum {
			return Value{}, false
		}
		return v, true
	}
	n, ok := evalNode(f.root, env)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
		return Value{}, false
	}
	return Value{Num: n, IsNum: true}, true
}

func evalNode(n *node, env map[string]Value) (float64, bool) {
	switch n.kind {
	case "num":
		return n.num, true
	case "ref":
		v, ok := env[n.key]
		if !ok || !v.IsNum {
			return 0, false
		}
		return v.Num, true
	case "neg":
		a, ok := evalNode(n.args[0], env)
		return -a, ok
	case "op":
		a, ok := evalNode(n.args[0], env)
		if !ok {
			return 0, false
		}
		b, ok := evalNode(n.args[1], env)
		if !ok {
			return 0, false
		}
		switch n.op {
		case '+':
			return a + b, true
		case '-':
			return a - b, true
		case '*':
			return a * b, true
		default:
			if b == 0 {
				return 0, false
			}
			return a / b, true
		}
	case "fn":
		vals := make([]float64, len(n.args))
		for i, a := range n.args {
			v, ok := evalNode(a, env)
			if !ok {
				return 0, false
			}
			vals[i] = v
		}
		switch n.fn {
		case "abs":
			return math.Abs(vals[0]), true
		case "min":
			m := vals[0]
			for _, v := range vals[1:] {
				m = math.Min(m, v)
			}
			return m, true
		case "max":
			m := vals[0]
			for _, v := range vals[1:] {
				m = math.Max(m, v)
			}
			return m, true
		case "round":
			digits := 0.0
			if len(vals) == 2 {
				digits = math.Max(0, math.Min(10, math.Trunc(vals[1])))
			}
			return roundHalfAway(vals[0], digits), true
		}
	}
	return 0, false
}

// roundHalfAway rounds half away from zero, as a reader expects (-2.5 -> -3), unlike JavaScript's
// Math.round. The TypeScript side implements the same rule.
func roundHalfAway(x, digits float64) float64 {
	p := math.Pow(10, digits)
	s := 1.0
	if x < 0 {
		s = -1
	}
	return s * math.Floor(math.Abs(x)*p+0.5) / p
}
