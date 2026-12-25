package shell

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// expandSubstitutions performs command substitution $(...) and arithmetic
// expansion $((...)) before lexing. Single-quoted text is left untouched.
func (s *Shell) expandSubstitutions(ctx context.Context, line string) string {
	var out strings.Builder
	quote := byte(0)
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == 1 && i+1 < len(line) {
			out.WriteByte(c)
			out.WriteByte(line[i+1])
			i++
			continue
		}
		if quote == '\'' {
			out.WriteByte(c)
			if c == '\'' {
				quote = 0
			}
			continue
		}
		if c == '\\' && i+1 < len(line) {
			out.WriteByte(c)
			out.WriteByte(line[i+1])
			i++
			continue
		}
		if c == '\'' && quote == 0 {
			quote = '\''
			out.WriteByte(c)
			continue
		}
		if c == '"' {
			if quote == '"' {
				quote = 0
			} else {
				quote = '"'
			}
			out.WriteByte(c)
			continue
		}
		if c == '$' && i+1 < len(line) {
			if i+2 < len(line) && line[i+1] == '(' && line[i+2] == '(' {
				end := findArithEnd(line, i+3)
				if end >= 0 {
					expr := line[i+3 : end]
					val, err := evalArith(expr, s.env)
					if err != nil {
						out.WriteString("0")
					} else {
						out.WriteString(strconv.FormatInt(val, 10))
					}
					i = end + 1 // skip both closing parens
					continue
				}
			}
			if line[i+1] == '(' {
				end := findCommandEnd(line, i+2)
				if end >= 0 {
					inner := line[i+2 : end]
					res, _ := s.runLocked(ctx, inner)
					res = strings.TrimRight(res, "\r\n")
					res = strings.ReplaceAll(res, "$", "\x01$")
					out.WriteString(res)
					i = end
					continue
				}
			}
		}
		out.WriteByte(c)
	}
	return out.String()
}

func findArithEnd(line string, start int) int {
	depth := 0
	for i := start; i < len(line); i++ {
		switch line[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
				continue
			}
			if i+1 < len(line) && line[i+1] == ')' {
				return i
			}
		}
	}
	return -1
}

func findCommandEnd(line string, start int) int {
	depth := 1
	quote := byte(0)
	for i := start; i < len(line); i++ {
		c := line[i]
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(line) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\\':
			if i+1 < len(line) {
				i++
			}
		case '\'', '"':
			quote = c
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

type arithParser struct {
	s   string
	pos int
	env map[string]string
}

func evalArith(expr string, env map[string]string) (int64, error) {
	p := &arithParser{s: expr, env: env}
	p.skipSpace()
	v, err := p.parseExpr()
	if err != nil {
		return 0, err
	}
	p.skipSpace()
	if p.pos < len(p.s) {
		return 0, fmt.Errorf("unexpected token %q", p.s[p.pos:])
	}
	return v, nil
}

func (p *arithParser) skipSpace() {
	for p.pos < len(p.s) && (p.s[p.pos] == ' ' || p.s[p.pos] == '\t' || p.s[p.pos] == '\n') {
		p.pos++
	}
}

func (p *arithParser) parseExpr() (int64, error) {
	left, err := p.parseTerm()
	if err != nil {
		return 0, err
	}
	for {
		p.skipSpace()
		if p.pos >= len(p.s) || (p.s[p.pos] != '+' && p.s[p.pos] != '-') {
			break
		}
		op := p.s[p.pos]
		p.pos++
		right, err := p.parseTerm()
		if err != nil {
			return 0, err
		}
		if op == '+' {
			left += right
		} else {
			left -= right
		}
	}
	return left, nil
}

func (p *arithParser) parseTerm() (int64, error) {
	left, err := p.parseUnary()
	if err != nil {
		return 0, err
	}
	for {
		p.skipSpace()
		if p.pos >= len(p.s) || (p.s[p.pos] != '*' && p.s[p.pos] != '/' && p.s[p.pos] != '%') {
			break
		}
		op := p.s[p.pos]
		p.pos++
		right, err := p.parseUnary()
		if err != nil {
			return 0, err
		}
		switch op {
		case '*':
			left *= right
		case '/':
			if right == 0 {
				return 0, fmt.Errorf("division by zero")
			}
			left /= right
		case '%':
			if right == 0 {
				return 0, fmt.Errorf("division by zero")
			}
			left %= right
		}
	}
	return left, nil
}

func (p *arithParser) parseUnary() (int64, error) {
	p.skipSpace()
	if p.pos < len(p.s) && (p.s[p.pos] == '+' || p.s[p.pos] == '-') {
		op := p.s[p.pos]
		p.pos++
		v, err := p.parseUnary()
		if err != nil {
			return 0, err
		}
		if op == '-' {
			return -v, nil
		}
		return v, nil
	}
	return p.parsePrimary()
}

func (p *arithParser) parsePrimary() (int64, error) {
	p.skipSpace()
	if p.pos >= len(p.s) {
		return 0, fmt.Errorf("unexpected end")
	}
	c := p.s[p.pos]
	if c == '(' {
		p.pos++
		v, err := p.parseExpr()
		if err != nil {
			return 0, err
		}
		p.skipSpace()
		if p.pos >= len(p.s) || p.s[p.pos] != ')' {
			return 0, fmt.Errorf("missing )")
		}
		p.pos++
		return v, nil
	}
	if c >= '0' && c <= '9' {
		start := p.pos
		for p.pos < len(p.s) && p.s[p.pos] >= '0' && p.s[p.pos] <= '9' {
			p.pos++
		}
		return strconv.ParseInt(p.s[start:p.pos], 10, 64)
	}
	if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
		start := p.pos
		for p.pos < len(p.s) && (p.s[p.pos] == '_' || p.s[p.pos] >= 'a' && p.s[p.pos] <= 'z' || p.s[p.pos] >= 'A' && p.s[p.pos] <= 'Z' || p.s[p.pos] >= '0' && p.s[p.pos] <= '9') {
			p.pos++
		}
		name := p.s[start:p.pos]
		if v, ok := p.env[name]; ok {
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				return n, nil
			}
		}
		return 0, fmt.Errorf("unknown variable %s", name)
	}
	return 0, fmt.Errorf("unexpected character %q", c)
}
