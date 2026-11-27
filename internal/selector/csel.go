package selector

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

var (
	ErrSyntax       = errors.New("синтаксическая ошибка CSEL-выражения")
	ErrUnknownField = errors.New("неизвестное поле CSEL")
)

type tokenKind int

const (
	tokEOF tokenKind = iota
	tokIdent
	tokString
	tokLParen
	tokRParen
	tokAnd // &&
	tokOr  // ||
	tokEq  // ==
	tokNeq // !=
	tokPre // =^
	tokReg // =~
)

type token struct {
	kind tokenKind
	val  string
	pos  int
}

func tokenize(src string) ([]token, error) {
	var out []token
	i := 0
	n := len(src)
	for i < n {
		c := src[i]
		if unicode.IsSpace(rune(c)) {
			i++
			continue
		}
		switch c {
		case '(':
			out = append(out, token{kind: tokLParen, val: "(", pos: i})
			i++
		case ')':
			out = append(out, token{kind: tokRParen, val: ")", pos: i})
			i++
		case '&':
			if i+1 < n && src[i+1] == '&' {
				out = append(out, token{kind: tokAnd, val: "&&", pos: i})
				i += 2
			} else {
				return nil, fmt.Errorf("%w: ожидалось '&&' на позиции %d", ErrSyntax, i)
			}
		case '|':
			if i+1 < n && src[i+1] == '|' {
				out = append(out, token{kind: tokOr, val: "||", pos: i})
				i += 2
			} else {
				return nil, fmt.Errorf("%w: ожидалось '||' на позиции %d", ErrSyntax, i)
			}
		case '=':
			if i+1 < n {
				switch src[i+1] {
				case '=':
					out = append(out, token{kind: tokEq, val: "==", pos: i})
					i += 2
					continue
				case '^':
					out = append(out, token{kind: tokPre, val: "=^", pos: i})
					i += 2
					continue
				case '~':
					out = append(out, token{kind: tokReg, val: "=~", pos: i})
					i += 2
					continue
				}
			}
			return nil, fmt.Errorf("%w: неизвестный оператор на позиции %d (ожидалось ==, =^ или =~)", ErrSyntax, i)
		case '!':
			if i+1 < n && src[i+1] == '=' {
				out = append(out, token{kind: tokNeq, val: "!=", pos: i})
				i += 2
			} else {
				return nil, fmt.Errorf("%w: ожидалось '!=' на позиции %d", ErrSyntax, i)
			}
		case '"', '\'':
			quote := c
			start := i
			i++
			var sb strings.Builder
			closed := false
			for i < n {
				ch := src[i]
				if ch == '\\' && i+1 < n {
					i++
					sb.WriteByte(src[i])
					i++
					continue
				}
				if ch == quote {
					closed = true
					i++
					break
				}
				sb.WriteByte(ch)
				i++
			}
			if !closed {
				return nil, fmt.Errorf("%w: незакрытая строка с позиции %d", ErrSyntax, start)
			}
			out = append(out, token{kind: tokString, val: sb.String(), pos: start})
		default:
			if isIdentStart(c) {
				start := i
				for i < n && isIdentPart(src[i]) {
					i++
				}
				word := src[start:i]
				switch strings.ToLower(word) {
				case "and":
					out = append(out, token{kind: tokAnd, val: "&&", pos: start})
				case "or":
					out = append(out, token{kind: tokOr, val: "||", pos: start})
				default:
					out = append(out, token{kind: tokIdent, val: word, pos: start})
				}
			} else {
				return nil, fmt.Errorf("%w: неожиданный символ %q на позиции %d", ErrSyntax, c, i)
			}
		}
	}
	out = append(out, token{kind: tokEOF, pos: n})
	return out, nil
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9') || c == '.'
}

// Node — узел AST выражения CSEL.
type Node interface {
	toSQL(args *[]any, startIdx int) (string, error)
	eval(t EvalTarget) bool
}

// EvalTarget задаёт поля ассета/компонента для проверки CSEL в памяти.
type EvalTarget struct {
	Format  string
	Path    string
	Group   string
	Name    string
	Version string
}

type binaryNode struct {
	op    tokenKind // tokAnd | tokOr
	left  Node
	right Node
}

func (b *binaryNode) toSQL(args *[]any, startIdx int) (string, error) {
	l, err := b.left.toSQL(args, startIdx)
	if err != nil {
		return "", err
	}
	r, err := b.right.toSQL(args, startIdx)
	if err != nil {
		return "", err
	}
	op := "AND"
	if b.op == tokOr {
		op = "OR"
	}
	return fmt.Sprintf("(%s %s %s)", l, op, r), nil
}

func (b *binaryNode) eval(t EvalTarget) bool {
	if b.op == tokOr {
		return b.left.eval(t) || b.right.eval(t)
	}
	return b.left.eval(t) && b.right.eval(t)
}

type compareNode struct {
	field string
	op    tokenKind
	value string
	re    *regexp.Regexp
}

var allowedFieldSQL = map[string]string{
	"format":             "r.format",
	"path":               "a.path",
	"coordinate.group":   "COALESCE(c.namespace, '')",
	"coordinate.name":    "COALESCE(c.name, '')",
	"coordinate.version": "COALESCE(c.version, '')",
}

func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func (c *compareNode) toSQL(args *[]any, startIdx int) (string, error) {
	col, ok := allowedFieldSQL[c.field]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrUnknownField, c.field)
	}
	idx := startIdx + len(*args)
	switch c.op {
	case tokEq:
		*args = append(*args, c.value)
		return fmt.Sprintf("%s = $%d", col, idx), nil
	case tokNeq:
		*args = append(*args, c.value)
		return fmt.Sprintf("%s <> $%d", col, idx), nil
	case tokPre:
		*args = append(*args, escapeLike(c.value)+"%")
		return fmt.Sprintf("%s LIKE $%d ESCAPE '\\'", col, idx), nil
	case tokReg:
		*args = append(*args, c.value)
		return fmt.Sprintf("%s ~ $%d", col, idx), nil
	default:
		return "", ErrSyntax
	}
}

func (c *compareNode) eval(t EvalTarget) bool {
	var fieldVal string
	switch c.field {
	case "format":
		fieldVal = t.Format
	case "path":
		fieldVal = t.Path
	case "coordinate.group":
		fieldVal = t.Group
	case "coordinate.name":
		fieldVal = t.Name
	case "coordinate.version":
		fieldVal = t.Version
	}
	switch c.op {
	case tokEq:
		return fieldVal == c.value
	case tokNeq:
		return fieldVal != c.value
	case tokPre:
		return strings.HasPrefix(fieldVal, c.value)
	case tokReg:
		return c.re != nil && c.re.MatchString(fieldVal)
	default:
		return false
	}
}

type parser struct {
	tokens []token
	pos    int
}

func (p *parser) peek() token {
	if p.pos >= len(p.tokens) {
		return token{kind: tokEOF}
	}
	return p.tokens[p.pos]
}

func (p *parser) next() token {
	t := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return t
}

func (p *parser) parseOr() (Node, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokOr {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = &binaryNode{op: tokOr, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parseAnd() (Node, error) {
	left, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == tokAnd {
		p.next()
		right, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		left = &binaryNode{op: tokAnd, left: left, right: right}
	}
	return left, nil
}

func (p *parser) parsePrimary() (Node, error) {
	t := p.peek()
	if t.kind == tokLParen {
		p.next()
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != tokRParen {
			return nil, fmt.Errorf("%w: ожидалась закрывающая скобка ')'", ErrSyntax)
		}
		p.next()
		return inner, nil
	}
	if t.kind != tokIdent {
		return nil, fmt.Errorf("%w: ожидалось имя поля на позиции %d", ErrSyntax, t.pos)
	}
	p.next()
	field := strings.ToLower(t.val)
	if _, ok := allowedFieldSQL[field]; !ok {
		return nil, fmt.Errorf("%w: %q (допустимы: format, path, coordinate.group, coordinate.name, coordinate.version)", ErrUnknownField, t.val)
	}

	op := p.next()
	switch op.kind {
	case tokEq, tokNeq, tokPre, tokReg:
	default:
		return nil, fmt.Errorf("%w: ожидался оператор ==, !=, =^ или =~ после %q", ErrSyntax, t.val)
	}

	valTok := p.next()
	if valTok.kind != tokString {
		return nil, fmt.Errorf("%w: ожидался строковый литерал в кавычках после %q", ErrSyntax, op.val)
	}

	node := &compareNode{
		field: field,
		op:    op.kind,
		value: valTok.val,
	}
	if op.kind == tokReg {
		// Валидируем через RE2 (Go regexp гарантирует линейное время O(n) без риска ReDoS)
		compiled, err := regexp.Compile(valTok.val)
		if err != nil {
			return nil, fmt.Errorf("%w: некорректное регулярное выражение %q: %v", ErrSyntax, valTok.val, err)
		}
		node.re = compiled
	}
	return node, nil
}

// Parse разбирает и валидирует выражение CSEL, возвращая AST.
func Parse(expr string) (Node, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, fmt.Errorf("%w: пустое выражение", ErrSyntax)
	}
	toks, err := tokenize(expr)
	if err != nil {
		return nil, err
	}
	p := &parser{tokens: toks}
	node, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tokEOF {
		return nil, fmt.Errorf("%w: неожиданный токен %q на позиции %d", ErrSyntax, p.peek().val, p.peek().pos)
	}
	return node, nil
}

// CompileToSQL компилирует CSEL-выражение в параметризованное условие WHERE для PostgreSQL.
func CompileToSQL(expr string, startArgIdx int) (whereSQL string, args []any, err error) {
	ast, err := Parse(expr)
	if err != nil {
		return "", nil, err
	}
	whereSQL, err = ast.toSQL(&args, startArgIdx)
	return whereSQL, args, err
}

// Evaluate вычисляет CSEL-выражение в памяти для указанного артефакта.
func Evaluate(expr string, target EvalTarget) (bool, error) {
	ast, err := Parse(expr)
	if err != nil {
		return false, err
	}
	return ast.eval(target), nil
}
