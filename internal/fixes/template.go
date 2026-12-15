package fixes

import (
	"fmt"
	"strings"

	"cel.dev/cel-go/cel"
)

// Template is a string with {expr} parts.
type Template struct {
	parts []part
}

type part struct {
	lit     string
	capture string      // a rename capture, substituted as is
	prog    cel.Program // a CEL expression
	src     string
}

// Static reports whether the template has no {expr} parts.
func (t *Template) Static() bool {
	for _, p := range t.parts {
		if p.prog != nil || p.capture != "" {
			return false
		}
	}
	return true
}

// Parse compiles src. captures names the rename captures {name} may refer to.
func Parse(env *cel.Env, src string, captures []string) (*Template, error) {
	t := &Template{}
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			t.parts = append(t.parts, part{lit: lit.String()})
			lit.Reset()
		}
	}
	isCap := map[string]bool{}
	for _, c := range captures {
		isCap[c] = true
	}
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch {
		case c == '{' && i+1 < len(src) && src[i+1] == '{':
			lit.WriteByte('{')
			i++
		case c == '}' && i+1 < len(src) && src[i+1] == '}':
			lit.WriteByte('}')
			i++
		case c == '$' && i+1 < len(src) && (src[i+1] == '{' || src[i+1] == '$'):
			// ${VAR} (and $$) belong to Compose: copy through to the closing brace.
			if src[i+1] == '$' {
				lit.WriteString("$$")
				i++
				continue
			}
			end := strings.IndexByte(src[i:], '}')
			if end < 0 {
				return nil, fmt.Errorf("unclosed ${ at %d", i)
			}
			lit.WriteString(src[i : i+end+1])
			i += end
		case c == '{':
			end, err := closing(src, i)
			if err != nil {
				return nil, err
			}
			expr := strings.TrimSpace(src[i+1 : end])
			flush()
			if isCap[expr] {
				t.parts = append(t.parts, part{capture: expr, src: expr})
			} else {
				ast, iss := env.Compile(expr)
				if iss.Err() != nil {
					return nil, fmt.Errorf("{%s}: %w", expr, iss.Err())
				}
				prog, err := env.Program(ast, cel.CostLimit(100_000))
				if err != nil {
					return nil, fmt.Errorf("{%s}: %w", expr, err)
				}
				t.parts = append(t.parts, part{prog: prog, src: expr})
			}
			i = end
		case c == '}':
			return nil, fmt.Errorf("unmatched } at %d (write }} for a literal one)", i)
		default:
			lit.WriteByte(c)
		}
	}
	flush()
	return t, nil
}

// closing finds the } that ends the expression opened at i, skipping nested braces
// and quoted CEL strings.
func closing(s string, i int) (int, error) {
	depth := 0
	var quote byte
	for j := i; j < len(s); j++ {
		c := s[j]
		switch {
		case quote != 0:
			if c == '\\' {
				j++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return j, nil
			}
		}
	}
	return 0, fmt.Errorf("unclosed { at %d", i)
}

// Eval renders the template. A computed part's $ is doubled, so Compose reads the
// value literally; ${VAR} written in the template itself is kept for Compose.
func (t *Template) Eval(vars map[string]any, captures map[string]string) (string, error) {
	if t == nil {
		return "", nil
	}
	var b strings.Builder
	for _, p := range t.parts {
		switch {
		case p.prog != nil:
			v, _, err := p.prog.Eval(vars)
			if err != nil {
				return "", fmt.Errorf("{%s}: %w", p.src, err)
			}
			b.WriteString(strings.ReplaceAll(fmt.Sprint(v.Value()), "$", "$$"))
		case p.capture != "":
			b.WriteString(captures[p.capture])
		default:
			b.WriteString(p.lit)
		}
	}
	return b.String(), nil
}
