package shell

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

type awkVal struct {
	num   float64
	str   string
	isNum bool
}

func awkNum(n float64) awkVal { return awkVal{num: n, str: formatAwkNum(n), isNum: true} }
func awkStr(s string) awkVal  { return awkVal{str: s} }
func (v awkVal) String() string {
	if v.isNum {
		return v.str
	}
	return v.str
}
func (v awkVal) Float() float64 {
	if v.isNum {
		return v.num
	}
	n, _ := strconv.ParseFloat(strings.TrimSpace(v.str), 64)
	return n
}
func (v awkVal) Int() int { return int(v.Float()) }
func (v awkVal) Bool() bool {
	if v.isNum {
		return v.num != 0
	}
	return v.str != ""
}
func (v awkVal) IsNumeric() bool {
	if v.isNum {
		return true
	}
	_, err := strconv.ParseFloat(strings.TrimSpace(v.str), 64)
	return err == nil && strings.TrimSpace(v.str) != ""
}
func formatAwkNum(n float64) string {
	if n == math.Trunc(n) && math.Abs(n) < 1e15 {
		return strconv.FormatInt(int64(n), 10)
	}
	return strconv.FormatFloat(n, 'g', 10, 64)
}

type awkTokKind int

const (
	awkEOF awkTokKind = iota
	awkNewline
	awkIdent
	awkNumber
	awkString
	awkRegex
	awkOp
)

type awkTok struct {
	kind awkTokKind
	val  string
}

type awkLexer struct {
	src string
	pos int
}

func (l *awkLexer) next() (awkTok, error) {
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if c == ' ' || c == '\t' || c == '\r' {
			l.pos++
			continue
		}
		if c == '\\' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '\n' {
			l.pos += 2
			continue
		}
		if c == '#' {
			for l.pos < len(l.src) && l.src[l.pos] != '\n' {
				l.pos++
			}
			continue
		}
		break
	}
	if l.pos >= len(l.src) {
		return awkTok{kind: awkEOF}, nil
	}
	c := l.src[l.pos]
	if c == '\n' {
		l.pos++
		return awkTok{kind: awkNewline, val: "\n"}, nil
	}
	if c == '"' {
		l.pos++
		var sb strings.Builder
		for l.pos < len(l.src) {
			ch := l.src[l.pos]
			l.pos++
			if ch == '\\' && l.pos < len(l.src) {
				next := l.src[l.pos]
				l.pos++
				switch next {
				case 'n':
					sb.WriteByte('\n')
				case 't':
					sb.WriteByte('\t')
				case 'r':
					sb.WriteByte('\r')
				case '\\':
					sb.WriteByte('\\')
				case '"':
					sb.WriteByte('"')
				default:
					sb.WriteByte(next)
				}
				continue
			}
			if ch == '"' {
				return awkTok{kind: awkString, val: sb.String()}, nil
			}
			sb.WriteByte(ch)
		}
		return awkTok{}, fmt.Errorf("unterminated string")
	}
	if c >= '0' && c <= '9' || (c == '.' && l.pos+1 < len(l.src) && l.src[l.pos+1] >= '0' && l.src[l.pos+1] <= '9') {
		start := l.pos
		for l.pos < len(l.src) && (l.src[l.pos] >= '0' && l.src[l.pos] <= '9' || l.src[l.pos] == '.') {
			l.pos++
		}
		if l.pos < len(l.src) && (l.src[l.pos] == 'e' || l.src[l.pos] == 'E') {
			l.pos++
			if l.pos < len(l.src) && (l.src[l.pos] == '+' || l.src[l.pos] == '-') {
				l.pos++
			}
			for l.pos < len(l.src) && l.src[l.pos] >= '0' && l.src[l.pos] <= '9' {
				l.pos++
			}
		}
		return awkTok{kind: awkNumber, val: l.src[start:l.pos]}, nil
	}
	if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
		start := l.pos
		for l.pos < len(l.src) && (l.src[l.pos] == '_' || l.src[l.pos] >= 'a' && l.src[l.pos] <= 'z' || l.src[l.pos] >= 'A' && l.src[l.pos] <= 'Z' || l.src[l.pos] >= '0' && l.src[l.pos] <= '9') {
			l.pos++
		}
		return awkTok{kind: awkIdent, val: l.src[start:l.pos]}, nil
	}
	// Regex literal only when preceded by pattern context is hard for a lexer;
	// treat '/' as regex when it starts a token and the next matching slash exists
	// and the preceding non-space char suggests a pattern position. Simpler:
	// parser asks lexer via regexAllowed flag? We handle regex in parser by
	// converting a leading '/' token sequence; lexer emits '/' op normally.
	// Operators.
	for _, op := range []string{"==", "!=", "<=", ">=", "&&", "||", "!~", "+=", "-=", "*=", "/=", "%=", "++", "--"} {
		if strings.HasPrefix(l.src[l.pos:], op) {
			l.pos += len(op)
			return awkTok{kind: awkOp, val: op}, nil
		}
	}
	l.pos++
	return awkTok{kind: awkOp, val: string(c)}, nil
}

// awkProgram / AST
type awkRule struct {
	pattern awkExpr
	action  *awkBlock
	begin   bool
	end     bool
	regex   string
}

type awkExpr interface{ eval(*awkCtx) (awkVal, error) }
type awkStmt interface {
	exec(*awkCtx) (awkFlow, error)
}

type awkFlow int

const (
	flowNormal awkFlow = iota
	flowBreak
	flowContinue
	flowNext
)

type awkBlock struct{ stmts []awkStmt }

func (b *awkBlock) exec(c *awkCtx) (awkFlow, error) {
	for _, s := range b.stmts {
		f, err := s.exec(c)
		if err != nil || f != flowNormal {
			return f, err
		}
	}
	return flowNormal, nil
}

type awkNumLit struct{ v float64 }

func (e awkNumLit) eval(*awkCtx) (awkVal, error) { return awkNum(e.v), nil }

type awkStrLit struct{ v string }

func (e awkStrLit) eval(*awkCtx) (awkVal, error) { return awkStr(e.v), nil }

type awkRegexLit struct{ re *regexp.Regexp }

func (e awkRegexLit) eval(c *awkCtx) (awkVal, error) {
	if e.re.MatchString(c.line) {
		return awkNum(1), nil
	}
	return awkNum(0), nil
}

type awkVarExpr struct{ name string }

func (e awkVarExpr) eval(c *awkCtx) (awkVal, error) { return c.getVar(e.name), nil }

type awkFieldExpr struct{ idx awkExpr }

func (e awkFieldExpr) eval(c *awkCtx) (awkVal, error) {
	v, err := e.idx.eval(c)
	if err != nil {
		return awkVal{}, err
	}
	return c.field(v.Int()), nil
}

type awkArrayExpr struct {
	name string
	key  awkExpr
}

func (e awkArrayExpr) eval(c *awkCtx) (awkVal, error) {
	k, err := e.key.eval(c)
	if err != nil {
		return awkVal{}, err
	}
	if m := c.arrays[e.name]; m != nil {
		return m[k.String()], nil
	}
	return awkVal{}, nil
}

type awkUnary struct {
	op string
	x  awkExpr
}

func (e awkUnary) eval(c *awkCtx) (awkVal, error) {
	v, err := e.x.eval(c)
	if err != nil {
		return awkVal{}, err
	}
	switch e.op {
	case "!":
		if v.Bool() {
			return awkNum(0), nil
		}
		return awkNum(1), nil
	case "-":
		return awkNum(-v.Float()), nil
	case "+":
		return awkNum(v.Float()), nil
	}
	return v, nil
}

type awkBinary struct {
	op          string
	left, right awkExpr
}

func (e awkBinary) eval(c *awkCtx) (awkVal, error) {
	if e.op == "&&" {
		l, err := e.left.eval(c)
		if err != nil {
			return awkVal{}, err
		}
		if !l.Bool() {
			return awkNum(0), nil
		}
		r, err := e.right.eval(c)
		if err != nil {
			return awkVal{}, err
		}
		if r.Bool() {
			return awkNum(1), nil
		}
		return awkNum(0), nil
	}
	if e.op == "||" {
		l, err := e.left.eval(c)
		if err != nil {
			return awkVal{}, err
		}
		if l.Bool() {
			return awkNum(1), nil
		}
		r, err := e.right.eval(c)
		if err != nil {
			return awkVal{}, err
		}
		if r.Bool() {
			return awkNum(1), nil
		}
		return awkNum(0), nil
	}
	l, err := e.left.eval(c)
	if err != nil {
		return awkVal{}, err
	}
	r, err := e.right.eval(c)
	if err != nil {
		return awkVal{}, err
	}
	switch e.op {
	case "+":
		return awkNum(l.Float() + r.Float()), nil
	case "-":
		return awkNum(l.Float() - r.Float()), nil
	case "*":
		return awkNum(l.Float() * r.Float()), nil
	case "/":
		if r.Float() == 0 {
			return awkVal{}, fmt.Errorf("division by zero")
		}
		return awkNum(l.Float() / r.Float()), nil
	case "%":
		if r.Float() == 0 {
			return awkVal{}, fmt.Errorf("division by zero")
		}
		return awkNum(math.Mod(l.Float(), r.Float())), nil
	case "==", "!=", "<", "<=", ">", ">=":
		var ok bool
		if l.IsNumeric() && r.IsNumeric() {
			a, b := l.Float(), r.Float()
			switch e.op {
			case "==":
				ok = a == b
			case "!=":
				ok = a != b
			case "<":
				ok = a < b
			case "<=":
				ok = a <= b
			case ">":
				ok = a > b
			case ">=":
				ok = a >= b
			}
		} else {
			a, b := l.String(), r.String()
			switch e.op {
			case "==":
				ok = a == b
			case "!=":
				ok = a != b
			case "<":
				ok = a < b
			case "<=":
				ok = a <= b
			case ">":
				ok = a > b
			case ">=":
				ok = a >= b
			}
		}
		if ok {
			return awkNum(1), nil
		}
		return awkNum(0), nil
	case "~", "!~":
		re, err := regexp.Compile(r.String())
		if err != nil {
			return awkVal{}, err
		}
		ok := re.MatchString(l.String())
		if e.op == "!~" {
			ok = !ok
		}
		if ok {
			return awkNum(1), nil
		}
		return awkNum(0), nil
	case ".":
		return awkStr(l.String() + r.String()), nil
	}
	return awkVal{}, fmt.Errorf("unknown operator %s", e.op)
}

type awkCall struct {
	name string
	args []awkExpr
}

func (e awkCall) eval(c *awkCtx) (awkVal, error) {
	vals := make([]awkVal, len(e.args))
	for i, a := range e.args {
		v, err := a.eval(c)
		if err != nil {
			return awkVal{}, err
		}
		vals[i] = v
	}
	switch e.name {
	case "length":
		if len(vals) == 0 {
			return awkNum(float64(len([]rune(c.line)))), nil
		}
		return awkNum(float64(len([]rune(vals[0].String())))), nil
	case "int":
		if len(vals) < 1 {
			return awkNum(0), nil
		}
		return awkNum(math.Trunc(vals[0].Float())), nil
	case "sqrt":
		if len(vals) < 1 {
			return awkNum(0), nil
		}
		return awkNum(math.Sqrt(vals[0].Float())), nil
	case "tolower":
		if len(vals) < 1 {
			return awkStr(""), nil
		}
		return awkStr(strings.ToLower(vals[0].String())), nil
	case "toupper":
		if len(vals) < 1 {
			return awkStr(""), nil
		}
		return awkStr(strings.ToUpper(vals[0].String())), nil
	case "substr":
		if len(vals) < 2 {
			return awkStr(""), nil
		}
		rs := []rune(vals[0].String())
		start := vals[1].Int() - 1
		if start < 0 {
			start = 0
		}
		if start >= len(rs) {
			return awkStr(""), nil
		}
		end := len(rs)
		if len(vals) >= 3 {
			end = start + vals[2].Int()
			if end > len(rs) {
				end = len(rs)
			}
		}
		if end < start {
			end = start
		}
		return awkStr(string(rs[start:end])), nil
	case "index":
		if len(vals) < 2 {
			return awkNum(0), nil
		}
		idx := strings.Index(vals[0].String(), vals[1].String())
		if idx < 0 {
			return awkNum(0), nil
		}
		return awkNum(float64(len([]rune(vals[0].String()[:idx])) + 1)), nil
	case "sprintf":
		if len(vals) < 1 {
			return awkStr(""), nil
		}
		return awkStr(awkPrintf(vals[0].String(), vals[1:])), nil
	}
	return awkVal{}, fmt.Errorf("unsupported function: %s", e.name)
}

type awkAssign struct {
	lv  awkLValue
	op  string
	val awkExpr
}

func (s awkAssign) exec(c *awkCtx) (awkFlow, error) {
	v, err := s.val.eval(c)
	if err != nil {
		return flowNormal, err
	}
	if s.op != "=" {
		cur, err := s.lv.get(c)
		if err != nil {
			return flowNormal, err
		}
		switch s.op {
		case "+=":
			v = awkNum(cur.Float() + v.Float())
		case "-=":
			v = awkNum(cur.Float() - v.Float())
		case "*=":
			v = awkNum(cur.Float() * v.Float())
		case "/=":
			if v.Float() == 0 {
				return flowNormal, fmt.Errorf("division by zero")
			}
			v = awkNum(cur.Float() / v.Float())
		case "%=":
			v = awkNum(math.Mod(cur.Float(), v.Float()))
		}
	}
	return flowNormal, s.lv.set(c, v)
}

type awkLValue interface {
	get(*awkCtx) (awkVal, error)
	set(*awkCtx, awkVal) error
}

type awkVarLV struct{ name string }

func (l awkVarLV) get(c *awkCtx) (awkVal, error) { return c.getVar(l.name), nil }
func (l awkVarLV) set(c *awkCtx, v awkVal) error { c.setVar(l.name, v); return nil }

type awkFieldLV struct{ idx awkExpr }

func (l awkFieldLV) get(c *awkCtx) (awkVal, error) {
	v, err := l.idx.eval(c)
	if err != nil {
		return awkVal{}, err
	}
	return c.field(v.Int()), nil
}
func (l awkFieldLV) set(c *awkCtx, v awkVal) error {
	idx, err := l.idx.eval(c)
	if err != nil {
		return err
	}
	n := idx.Int()
	for len(c.fields) <= n {
		c.fields = append(c.fields, "")
	}
	if n == 0 {
		c.line = v.String()
		c.fields = c.splitFields(c.line)
		return nil
	}
	c.fields[n] = v.String()
	c.line = strings.Join(c.fields[1:], c.fs())
	return nil
}

type awkArrayLV struct {
	name string
	key  awkExpr
}

func (l awkArrayLV) get(c *awkCtx) (awkVal, error) {
	k, err := l.key.eval(c)
	if err != nil {
		return awkVal{}, err
	}
	if m := c.arrays[l.name]; m != nil {
		return m[k.String()], nil
	}
	return awkVal{}, nil
}
func (l awkArrayLV) set(c *awkCtx, v awkVal) error {
	k, err := l.key.eval(c)
	if err != nil {
		return err
	}
	if c.arrays[l.name] == nil {
		c.arrays[l.name] = map[string]awkVal{}
	}
	c.arrays[l.name][k.String()] = v
	return nil
}

type awkPrint struct {
	args   []awkExpr
	printf bool
}

func (s awkPrint) exec(c *awkCtx) (awkFlow, error) {
	if s.printf {
		if len(s.args) == 0 {
			return flowNormal, nil
		}
		vals := make([]awkVal, len(s.args))
		for i, a := range s.args {
			v, err := a.eval(c)
			if err != nil {
				return flowNormal, err
			}
			vals[i] = v
		}
		c.out.WriteString(awkPrintf(vals[0].String(), vals[1:]))
		return flowNormal, nil
	}
	if len(s.args) == 0 {
		c.out.WriteString(c.line + c.ors())
		return flowNormal, nil
	}
	parts := make([]string, len(s.args))
	for i, a := range s.args {
		v, err := a.eval(c)
		if err != nil {
			return flowNormal, err
		}
		parts[i] = v.String()
	}
	c.out.WriteString(strings.Join(parts, c.ofs()) + c.ors())
	return flowNormal, nil
}

type awkIf struct {
	cond awkExpr
	then awkStmt
	els  awkStmt
}

func (s awkIf) exec(c *awkCtx) (awkFlow, error) {
	v, err := s.cond.eval(c)
	if err != nil {
		return flowNormal, err
	}
	if v.Bool() {
		return s.then.exec(c)
	}
	if s.els != nil {
		return s.els.exec(c)
	}
	return flowNormal, nil
}

type awkWhile struct {
	cond awkExpr
	body awkStmt
}

func (s awkWhile) exec(c *awkCtx) (awkFlow, error) {
	for i := 0; i < 1000000; i++ {
		v, err := s.cond.eval(c)
		if err != nil {
			return flowNormal, err
		}
		if !v.Bool() {
			return flowNormal, nil
		}
		f, err := s.body.exec(c)
		if err != nil {
			return flowNormal, err
		}
		if f == flowBreak {
			return flowNormal, nil
		}
		if f == flowNext {
			return f, nil
		}
	}
	return flowNormal, fmt.Errorf("loop limit exceeded")
}

type awkFor struct {
	init awkStmt
	cond awkExpr
	post awkStmt
	body awkStmt
}

func (s awkFor) exec(c *awkCtx) (awkFlow, error) {
	if s.init != nil {
		if _, err := s.init.exec(c); err != nil {
			return flowNormal, err
		}
	}
	for i := 0; i < 1000000; i++ {
		if s.cond != nil {
			v, err := s.cond.eval(c)
			if err != nil {
				return flowNormal, err
			}
			if !v.Bool() {
				return flowNormal, nil
			}
		}
		f, err := s.body.exec(c)
		if err != nil {
			return flowNormal, err
		}
		if f == flowBreak {
			return flowNormal, nil
		}
		if f == flowNext {
			return f, nil
		}
		if s.post != nil {
			if _, err := s.post.exec(c); err != nil {
				return flowNormal, err
			}
		}
	}
	return flowNormal, fmt.Errorf("loop limit exceeded")
}

type awkFlowStmt struct{ flow awkFlow }

func (s awkFlowStmt) exec(*awkCtx) (awkFlow, error) { return s.flow, nil }

type awkExprStmt struct{ e awkExpr }

func (s awkExprStmt) exec(c *awkCtx) (awkFlow, error) {
	_, err := s.e.eval(c)
	return flowNormal, err
}

type awkIncStmt struct {
	lv  awkLValue
	dec bool
	pre bool
}

func (s awkIncStmt) exec(c *awkCtx) (awkFlow, error) {
	cur, err := s.lv.get(c)
	if err != nil {
		return flowNormal, err
	}
	n := cur.Float()
	if s.dec {
		n--
	} else {
		n++
	}
	return flowNormal, s.lv.set(c, awkNum(n))
}

type awkIncExpr struct {
	lv  awkLValue
	dec bool
	pre bool
}

func (e awkIncExpr) eval(c *awkCtx) (awkVal, error) {
	cur, err := e.lv.get(c)
	if err != nil {
		return awkVal{}, err
	}
	n := cur.Float()
	next := n + 1
	if e.dec {
		next = n - 1
	}
	if err := e.lv.set(c, awkNum(next)); err != nil {
		return awkVal{}, err
	}
	if e.pre {
		return awkNum(next), nil
	}
	return awkNum(n), nil
}

type awkParser struct {
	toks []awkTok
	pos  int
}

func (p *awkParser) peek() awkTok {
	if p.pos >= len(p.toks) {
		return awkTok{kind: awkEOF}
	}
	return p.toks[p.pos]
}
func (p *awkParser) next() awkTok {
	t := p.peek()
	if p.pos < len(p.toks) {
		p.pos++
	}
	return t
}
func (p *awkParser) skipSep() {
	for p.peek().kind == awkNewline || (p.peek().kind == awkOp && p.peek().val == ";") {
		p.pos++
	}
}
func (p *awkParser) expectOp(op string) error {
	t := p.next()
	if t.kind != awkOp || t.val != op {
		return fmt.Errorf("expected %q, got %q", op, t.val)
	}
	return nil
}
func (p *awkParser) expectIdent(name string) bool {
	if p.peek().kind == awkIdent && p.peek().val == name {
		p.pos++
		return true
	}
	return false
}

func tokenizeAwk(src string) ([]awkTok, error) {
	l := &awkLexer{src: src}
	var toks []awkTok
	for {
		t, err := l.next()
		if err != nil {
			return nil, err
		}
		toks = append(toks, t)
		if t.kind == awkEOF {
			break
		}
	}
	return toks, nil
}

// regex literals: pre-process tokens in parser by combining '/' ... '/' when a
// regex is expected in a pattern or match expression. To keep the lexer simple,
// convert slash-delimited runs in the source to a string token with marker?
// Instead lexer scans regex only when parser asks; we implement a helper that
// rewrites tokens from raw source positions is complex. Simpler: treat /.../
// as division operator unless preceded by ~/!~ or at pattern start; we handle
// regex literals by a lexer pass that recognizes '/' at start of token when
// the previous token is newline, '{', '}', ';', '~', '!~', or start, and finds
// a closing unescaped '/'.
func tokenizeAwkWithRegex(src string) ([]awkTok, error) {
	// Preprocess regex literals by scanning source and replacing with quoted
	// strings tagged by a sentinel; but division also uses '/'. Use context:
	// a regex starts after start/newline/;/{/}/~ /!~/(,/&&/||/!/==/!= etc, or when
	// previous token is an operator that expects an expression? Division follows
	// a value token. We track whether previous token ended a value.
	var toks []awkTok
	l := &awkLexer{src: src}
	prevEndsValue := false
	for {
		for l.pos < len(l.src) {
			c := l.src[l.pos]
			if c == ' ' || c == '\t' || c == '\r' {
				l.pos++
				continue
			}
			if c == '\\' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '\n' {
				l.pos += 2
				continue
			}
			if c == '#' {
				for l.pos < len(l.src) && l.src[l.pos] != '\n' {
					l.pos++
				}
				continue
			}
			break
		}
		if l.pos >= len(l.src) {
			toks = append(toks, awkTok{kind: awkEOF})
			break
		}
		if l.src[l.pos] == '/' && !prevEndsValue {
			// regex literal
			start := l.pos + 1
			i := start
			for i < len(l.src) {
				if l.src[i] == '\\' {
					i += 2
					continue
				}
				if l.src[i] == '/' {
					break
				}
				if l.src[i] == '\n' {
					break
				}
				i++
			}
			if i < len(l.src) && l.src[i] == '/' {
				pat := l.src[start:i]
				l.pos = i + 1
				toks = append(toks, awkTok{kind: awkRegex, val: pat})
				prevEndsValue = true
				continue
			}
		}
		t, err := l.next()
		if err != nil {
			return nil, err
		}
		toks = append(toks, t)
		switch t.kind {
		case awkIdent, awkNumber, awkString, awkRegex:
			prevEndsValue = true
		case awkOp:
			if t.val == ")" || t.val == "++" || t.val == "--" {
				prevEndsValue = true
			} else if t.val == "$" {
				prevEndsValue = false
			} else {
				prevEndsValue = false
			}
		default:
			prevEndsValue = false
		}
	}
	return toks, nil
}

func parseAwkProgram(src string) ([]awkRule, error) {
	toks, err := tokenizeAwkWithRegex(src)
	if err != nil {
		return nil, err
	}
	p := &awkParser{toks: toks}
	var rules []awkRule
	for {
		p.skipSep()
		if p.peek().kind == awkEOF {
			break
		}
		if p.expectIdent("BEGIN") {
			blk, err := p.parseBlock()
			if err != nil {
				return nil, err
			}
			rules = append(rules, awkRule{begin: true, action: blk})
			continue
		}
		if p.expectIdent("END") {
			blk, err := p.parseBlock()
			if err != nil {
				return nil, err
			}
			rules = append(rules, awkRule{end: true, action: blk})
			continue
		}
		if p.peek().kind == awkOp && p.peek().val == "{" {
			blk, err := p.parseBlock()
			if err != nil {
				return nil, err
			}
			rules = append(rules, awkRule{action: blk})
			continue
		}
		pat, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		rule := awkRule{pattern: pat}
		if p.peek().kind == awkOp && p.peek().val == "{" {
			blk, err := p.parseBlock()
			if err != nil {
				return nil, err
			}
			rule.action = blk
		}
		rules = append(rules, rule)
		p.skipSep()
	}
	return rules, nil
}

func (p *awkParser) parseBlock() (*awkBlock, error) {
	if err := p.expectOp("{"); err != nil {
		return nil, err
	}
	blk := &awkBlock{}
	for {
		p.skipSep()
		if p.peek().kind == awkEOF {
			return nil, fmt.Errorf("missing }")
		}
		if p.peek().kind == awkOp && p.peek().val == "}" {
			p.pos++
			return blk, nil
		}
		stmt, err := p.parseStmt()
		if err != nil {
			return nil, err
		}
		if stmt != nil {
			blk.stmts = append(blk.stmts, stmt)
		}
		p.skipSep()
	}
}

func (p *awkParser) parseStmt() (awkStmt, error) {
	t := p.peek()
	if t.kind == awkOp && t.val == "{" {
		return p.parseBlock()
	}
	if t.kind == awkOp && t.val == ";" {
		p.pos++
		return nil, nil
	}
	if t.kind == awkIdent {
		switch t.val {
		case "if":
			p.pos++
			if err := p.expectOp("("); err != nil {
				return nil, err
			}
			cond, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectOp(")"); err != nil {
				return nil, err
			}
			then, err := p.parseStmt()
			if err != nil {
				return nil, err
			}
			var els awkStmt
			save := p.pos
			p.skipSep()
			if p.expectIdent("else") {
				els, err = p.parseStmt()
				if err != nil {
					return nil, err
				}
			} else {
				p.pos = save
			}
			return awkIf{cond: cond, then: then, els: els}, nil
		case "while":
			p.pos++
			if err := p.expectOp("("); err != nil {
				return nil, err
			}
			cond, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectOp(")"); err != nil {
				return nil, err
			}
			body, err := p.parseStmt()
			if err != nil {
				return nil, err
			}
			return awkWhile{cond: cond, body: body}, nil
		case "for":
			p.pos++
			if err := p.expectOp("("); err != nil {
				return nil, err
			}
			var init awkStmt
			var cond awkExpr
			var post awkStmt
			var err error
			if !(p.peek().kind == awkOp && p.peek().val == ";") {
				init, err = p.parseSimpleStmt()
				if err != nil {
					return nil, err
				}
			}
			if p.peek().kind == awkOp && p.peek().val == ";" {
				p.pos++
			}
			if !(p.peek().kind == awkOp && p.peek().val == ";") {
				cond, err = p.parseExpr()
				if err != nil {
					return nil, err
				}
			}
			if p.peek().kind == awkOp && p.peek().val == ";" {
				p.pos++
			}
			if !(p.peek().kind == awkOp && p.peek().val == ")") {
				post, err = p.parseSimpleStmt()
				if err != nil {
					return nil, err
				}
			}
			if err := p.expectOp(")"); err != nil {
				return nil, err
			}
			body, err := p.parseStmt()
			if err != nil {
				return nil, err
			}
			return awkFor{init: init, cond: cond, post: post, body: body}, nil
		case "print", "printf":
			isPrintf := t.val == "printf"
			p.pos++
			var args []awkExpr
			if !(p.peek().kind == awkOp && (p.peek().val == ";" || p.peek().val == "}")) && p.peek().kind != awkNewline && p.peek().kind != awkEOF {
				for {
					e, err := p.parseExpr()
					if err != nil {
						return nil, err
					}
					args = append(args, e)
					if p.peek().kind == awkOp && p.peek().val == "," {
						p.pos++
						continue
					}
					break
				}
			}
			return awkPrint{args: args, printf: isPrintf}, nil
		case "break":
			p.pos++
			return awkFlowStmt{flow: flowBreak}, nil
		case "continue":
			p.pos++
			return awkFlowStmt{flow: flowContinue}, nil
		case "next":
			p.pos++
			return awkFlowStmt{flow: flowNext}, nil
		}
	}
	return p.parseSimpleStmt()
}

func (p *awkParser) parseSimpleStmt() (awkStmt, error) {
	// Try assignment / inc-dec, otherwise expression statement.
	save := p.pos
	if lv, err := p.parseLValue(); err == nil {
		t := p.peek()
		if t.kind == awkOp && (t.val == "=" || t.val == "+=" || t.val == "-=" || t.val == "*=" || t.val == "/=" || t.val == "%=") {
			p.pos++
			val, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			return awkAssign{lv: lv, op: t.val, val: val}, nil
		}
		if t.kind == awkOp && (t.val == "++" || t.val == "--") {
			p.pos++
			return awkIncStmt{lv: lv, dec: t.val == "--"}, nil
		}
	}
	p.pos = save
	e, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	return awkExprStmt{e: e}, nil
}

func (p *awkParser) parseLValue() (awkLValue, error) {
	t := p.peek()
	if t.kind == awkOp && t.val == "$" {
		p.pos++
		idx, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		return awkFieldLV{idx: idx}, nil
	}
	if t.kind != awkIdent {
		return nil, fmt.Errorf("not an lvalue")
	}
	p.pos++
	if p.peek().kind == awkOp && p.peek().val == "[" {
		p.pos++
		key, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if err := p.expectOp("]"); err != nil {
			return nil, err
		}
		return awkArrayLV{name: t.val, key: key}, nil
	}
	return awkVarLV{name: t.val}, nil
}

func (p *awkParser) parseExpr() (awkExpr, error) { return p.parseOr() }

func (p *awkParser) parseOr() (awkExpr, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == awkOp && p.peek().val == "||" {
		p.pos++
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = awkBinary{op: "||", left: left, right: right}
	}
	return left, nil
}
func (p *awkParser) parseAnd() (awkExpr, error) {
	left, err := p.parseCompare()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == awkOp && p.peek().val == "&&" {
		p.pos++
		right, err := p.parseCompare()
		if err != nil {
			return nil, err
		}
		left = awkBinary{op: "&&", left: left, right: right}
	}
	return left, nil
}
func (p *awkParser) parseCompare() (awkExpr, error) {
	left, err := p.parseConcat()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == awkOp {
		op := p.peek().val
		if op == "==" || op == "!=" || op == "<" || op == "<=" || op == ">" || op == ">=" || op == "~" || op == "!~" {
			p.pos++
			right, err := p.parseConcat()
			if err != nil {
				return nil, err
			}
			left = awkBinary{op: op, left: left, right: right}
			continue
		}
		break
	}
	return left, nil
}
func (p *awkParser) parseConcat() (awkExpr, error) {
	left, err := p.parseAdd()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		if t.kind == awkEOF || t.kind == awkNewline {
			break
		}
		if t.kind == awkOp && (t.val == ")" || t.val == "]" || t.val == "}" || t.val == "{" || t.val == "," || t.val == ";" || t.val == "==" || t.val == "!=" || t.val == "<" || t.val == "<=" || t.val == ">" || t.val == ">=" || t.val == "&&" || t.val == "||" || t.val == "~" || t.val == "!~" || t.val == "+" || t.val == "-" || t.val == "*" || t.val == "/" || t.val == "%" || t.val == "=" || t.val == "+=" || t.val == "-=" || t.val == "++" || t.val == "--") {
			break
		}
		// adjacent expression => string concatenation
		right, err := p.parseAdd()
		if err != nil {
			return nil, err
		}
		left = awkBinary{op: ".", left: left, right: right}
	}
	return left, nil
}
func (p *awkParser) parseAdd() (awkExpr, error) {
	left, err := p.parseMul()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == awkOp && (p.peek().val == "+" || p.peek().val == "-") {
		op := p.next().val
		right, err := p.parseMul()
		if err != nil {
			return nil, err
		}
		left = awkBinary{op: op, left: left, right: right}
	}
	return left, nil
}
func (p *awkParser) parseMul() (awkExpr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == awkOp && (p.peek().val == "*" || p.peek().val == "/" || p.peek().val == "%") {
		op := p.next().val
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = awkBinary{op: op, left: left, right: right}
	}
	return left, nil
}
func (p *awkParser) parseUnary() (awkExpr, error) {
	if p.peek().kind == awkOp && (p.peek().val == "!" || p.peek().val == "-" || p.peek().val == "+") {
		op := p.next().val
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return awkUnary{op: op, x: x}, nil
	}
	if p.peek().kind == awkOp && (p.peek().val == "++" || p.peek().val == "--") {
		op := p.next().val
		lv, err := p.parseLValue()
		if err != nil {
			return nil, err
		}
		return awkIncExpr{lv: lv, dec: op == "--", pre: true}, nil
	}
	e, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	if p.peek().kind == awkOp && (p.peek().val == "++" || p.peek().val == "--") {
		op := p.next().val
		if lv, ok := exprLValue(e); ok {
			return awkIncExpr{lv: lv, dec: op == "--", pre: false}, nil
		}
		return nil, fmt.Errorf("invalid ++ target")
	}
	return e, nil
}

func exprLValue(e awkExpr) (awkLValue, bool) {
	switch x := e.(type) {
	case awkVarExpr:
		return awkVarLV{name: x.name}, true
	case awkFieldExpr:
		return awkFieldLV{idx: x.idx}, true
	case awkArrayExpr:
		return awkArrayLV{name: x.name, key: x.key}, true
	}
	return nil, false
}

func (p *awkParser) parsePrimary() (awkExpr, error) {
	t := p.next()
	switch t.kind {
	case awkNumber:
		n, err := strconv.ParseFloat(t.val, 64)
		if err != nil {
			return nil, err
		}
		return awkNumLit{v: n}, nil
	case awkString:
		return awkStrLit{v: t.val}, nil
	case awkRegex:
		re, err := regexp.Compile(t.val)
		if err != nil {
			return nil, err
		}
		return awkRegexLit{re: re}, nil
	case awkIdent:
		if p.peek().kind == awkOp && p.peek().val == "(" {
			p.pos++
			var args []awkExpr
			if !(p.peek().kind == awkOp && p.peek().val == ")") {
				for {
					a, err := p.parseExpr()
					if err != nil {
						return nil, err
					}
					args = append(args, a)
					if p.peek().kind == awkOp && p.peek().val == "," {
						p.pos++
						continue
					}
					break
				}
			}
			if err := p.expectOp(")"); err != nil {
				return nil, err
			}
			return awkCall{name: t.val, args: args}, nil
		}
		if p.peek().kind == awkOp && p.peek().val == "[" {
			p.pos++
			key, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectOp("]"); err != nil {
				return nil, err
			}
			return awkArrayExpr{name: t.val, key: key}, nil
		}
		return awkVarExpr{name: t.val}, nil
	case awkOp:
		switch t.val {
		case "$":
			idx, err := p.parsePrimary()
			if err != nil {
				return nil, err
			}
			return awkFieldExpr{idx: idx}, nil
		case "(":
			e, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			if err := p.expectOp(")"); err != nil {
				return nil, err
			}
			return e, nil
		}
	}
	return nil, fmt.Errorf("unexpected token %q", t.val)
}

type awkCtx struct {
	vars     map[string]awkVal
	arrays   map[string]map[string]awkVal
	fields   []string
	line     string
	fsVal    string
	nr, fnr  int
	filename string
	out      *strings.Builder
}

func (c *awkCtx) fs() string {
	if c.fsVal == "" {
		return " "
	}
	return c.fsVal
}
func (c *awkCtx) ofs() string {
	if v, ok := c.vars["OFS"]; ok && v.String() != "" {
		return v.String()
	}
	return " "
}
func (c *awkCtx) ors() string {
	if v, ok := c.vars["ORS"]; ok && v.String() != "" {
		return v.String()
	}
	return "\n"
}
func (c *awkCtx) splitFields(line string) []string {
	fs := c.fs()
	if fs == " " {
		return append([]string{line}, strings.Fields(line)...)
	}
	if len(fs) == 1 {
		parts := strings.Split(line, fs)
		return append([]string{line}, parts...)
	}
	if re, err := regexp.Compile(fs); err == nil {
		parts := re.Split(line, -1)
		return append([]string{line}, parts...)
	}
	parts := strings.Split(line, fs)
	return append([]string{line}, parts...)
}
func (c *awkCtx) field(n int) awkVal {
	if n == 0 {
		return awkStr(c.line)
	}
	if n < 0 || n >= len(c.fields) {
		return awkStr("")
	}
	return awkStr(c.fields[n])
}
func (c *awkCtx) getVar(name string) awkVal {
	switch name {
	case "NF":
		return awkNum(float64(len(c.fields) - 1))
	case "NR":
		return awkNum(float64(c.nr))
	case "FNR":
		return awkNum(float64(c.fnr))
	case "FS":
		return awkStr(c.fs())
	case "OFS":
		return awkStr(c.ofs())
	case "ORS":
		return awkStr(c.ors())
	case "FILENAME":
		return awkStr(c.filename)
	}
	return c.vars[name]
}
func (c *awkCtx) setVar(name string, v awkVal) {
	switch name {
	case "FS":
		c.fsVal = v.String()
	case "OFS", "ORS":
		c.vars[name] = v
	default:
		c.vars[name] = v
	}
}

func (c *awkCtx) resetFields(line string) {
	c.line = line
	c.fields = c.splitFields(line)
}

func awkPrintf(format string, vals []awkVal) string {
	var out strings.Builder
	ai := 0
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			out.WriteByte(format[i])
			continue
		}
		if i+1 < len(format) && format[i+1] == '%' {
			out.WriteByte('%')
			i++
			continue
		}
		start := i
		i++
		for i < len(format) && strings.ContainsRune("-+ #0", rune(format[i])) {
			i++
		}
		for i < len(format) && format[i] >= '0' && format[i] <= '9' {
			i++
		}
		if i < len(format) && format[i] == '.' {
			i++
			for i < len(format) && format[i] >= '0' && format[i] <= '9' {
				i++
			}
		}
		if i >= len(format) {
			out.WriteString(format[start:])
			break
		}
		verb := format[i]
		spec := format[start : i+1]
		if verb == 'i' || verb == 'u' {
			spec = spec[:len(spec)-1] + "d"
			verb = 'd'
		}
		var v awkVal
		if ai < len(vals) {
			v = vals[ai]
			ai++
		}
		var arg any
		switch verb {
		case 'd', 'o', 'x', 'X', 'c':
			arg = v.Int()
		case 'e', 'E', 'f', 'g', 'G':
			arg = v.Float()
		default:
			arg = v.String()
		}
		out.WriteString(fmt.Sprintf(spec, arg))
	}
	return out.String()
}

func (s *Shell) cmdAwk(_ context.Context, args []string, stdin string) (string, string, int) {
	fs := " "
	vars := map[string]awkVal{}
	prog := ""
	var files []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch a {
		case "-F":
			if i+1 < len(args) {
				i++
				fs = args[i]
			}
		case "-v":
			if i+1 < len(args) {
				i++
				if k, v, ok := strings.Cut(args[i], "="); ok {
					if n, err := strconv.ParseFloat(v, 64); err == nil {
						vars[k] = awkNum(n)
					} else {
						vars[k] = awkStr(v)
					}
				}
			}
		default:
			if strings.HasPrefix(a, "-F") && len(a) > 2 {
				fs = a[2:]
			} else if strings.HasPrefix(a, "-v") && len(a) > 2 {
				if k, v, ok := strings.Cut(a[2:], "="); ok {
					if n, err := strconv.ParseFloat(v, 64); err == nil {
						vars[k] = awkNum(n)
					} else {
						vars[k] = awkStr(v)
					}
				}
			} else if prog == "" {
				prog = a
			} else {
				files = append(files, a)
			}
		}
	}
	if prog == "" {
		return "", "usage: awk [-F sep] [-v var=val] 'program' [file...]\n", 2
	}
	rules, err := parseAwkProgram(prog)
	if err != nil {
		return "", "awk: " + err.Error() + "\n", 2
	}
	ctx := &awkCtx{
		vars:   vars,
		arrays: map[string]map[string]awkVal{},
		fsVal:  fs,
		out:    &strings.Builder{},
	}
	runRules := func(line string, begin, end bool) (awkFlow, error) {
		ctx.resetFields(line)
		for _, r := range rules {
			if begin != r.begin || end != r.end {
				continue
			}
			if begin || end {
				if r.action == nil {
					continue
				}
				f, err := r.action.exec(ctx)
				if err != nil {
					return flowNormal, err
				}
				if f == flowNext {
					return f, nil
				}
				continue
			}
			if r.pattern != nil {
				v, err := r.pattern.eval(ctx)
				if err != nil {
					return flowNormal, err
				}
				if !v.Bool() {
					continue
				}
			}
			if r.action == nil {
				ctx.out.WriteString(ctx.line + ctx.ors())
				continue
			}
			f, err := r.action.exec(ctx)
			if err != nil {
				return flowNormal, err
			}
			if f == flowNext {
				return f, nil
			}
		}
		return flowNormal, nil
	}
	if _, err := runRules("", true, false); err != nil {
		return "", "awk: " + err.Error() + "\n", 1
	}
	process := func(name, data string) error {
		ctx.fnr = 0
		ctx.filename = name
		if data == "" {
			return nil
		}
		lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
		for _, line := range lines {
			line = strings.TrimSuffix(line, "\r")
			ctx.nr++
			ctx.fnr++
			if _, err := runRules(line, false, false); err != nil {
				return err
			}
		}
		return nil
	}
	if len(files) == 0 {
		if err := process("-", stdin); err != nil {
			return "", "awk: " + err.Error() + "\n", 1
		}
	} else {
		for _, f := range files {
			var data string
			if f == "-" {
				data = stdin
			} else {
				d, err := s.fs.ReadString(s.resolve(f))
				if err != nil {
					return "", "awk: " + f + ": " + err.Error() + "\n", 1
				}
				data = d
			}
			if err := process(f, data); err != nil {
				return "", "awk: " + err.Error() + "\n", 1
			}
		}
	}
	if _, err := runRules("", false, true); err != nil {
		return "", "awk: " + err.Error() + "\n", 1
	}
	return ctx.out.String(), "", 0
}
