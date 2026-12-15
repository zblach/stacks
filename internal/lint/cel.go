package lint

import (
	"fmt"
	"github.com/zblach/stacks/internal/updates"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"sync"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/ext"
)

// costLimit bounds one evaluation; a runaway rule fails as lint/rule-crashed.
const costLimit = 1_000_000

func newEnv() (*cel.Env, error) {
	return cel.NewEnv(
		cel.Variable("service", cel.DynType),
		cel.Variable("stack", cel.DynType),
		cel.Variable("workspace", cel.DynType),
		cel.Variable("config", cel.DynType),
		cel.Variable("item", cel.DynType),
		cel.Variable("vars", cel.MapType(cel.StringType, cel.StringType)),
		ext.Strings(),
		ext.Bindings(),
		ext.Lists(),
		ext.Sets(),
		cel.OptionalTypes(),
		// host(url): the host of a URL, lowercased, without port ("" if none).
		cel.Function("host",
			cel.Overload("host_string", []*cel.Type{cel.StringType}, cel.StringType,
				cel.UnaryBinding(func(v ref.Val) ref.Val { return types.String(hostOf(string(v.(types.String)))) }))),
		// tagshape(tag): the include pattern a tag implies by its own form, the one
		// stacks update uses when nothing else is set (1.27.0 -> ^\d+\.\d+\.\d+$).
		cel.Function("tagshape",
			cel.Overload("tagshape_string", []*cel.Type{cel.StringType}, cel.StringType,
				cel.UnaryBinding(func(v ref.Val) ref.Val { return types.String(updates.Shape(string(v.(types.String)))) }))),
		// re(s, pattern): RE2 match with the pattern compiled once; a bad pattern is false,
		// so a broken user regex reads as "doesn't match" (wud/tag-include relies on it).
		cel.Function("re",
			cel.Overload("re_string_string", []*cel.Type{cel.StringType, cel.StringType}, cel.BoolType,
				cel.BinaryBinding(func(s, p ref.Val) ref.Val {
					re, err := compileRe(string(p.(types.String)))
					if err != nil {
						return types.False
					}
					return types.Bool(re.MatchString(string(s.(types.String))))
				}))),
	)
}

var reCache sync.Map

func compileRe(p string) (*regexp.Regexp, error) {
	if v, ok := reCache.Load(p); ok {
		if re, ok := v.(*regexp.Regexp); ok {
			return re, nil
		}
		return nil, v.(error)
	}
	re, err := regexp.Compile(p)
	if err != nil {
		reCache.Store(p, err)
		return nil, err
	}
	reCache.Store(p, re)
	return re, nil
}

func hostOf(u string) string {
	if u == "" {
		return ""
	}
	if !strings.Contains(u, "://") {
		u = "http://" + u
	}
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return strings.ToLower(p.Hostname())
}

func program(env *cel.Env, expr string) (cel.Program, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, fmt.Errorf("empty expression")
	}
	ast, iss := env.Compile(expr)
	if iss.Err() != nil {
		return nil, iss.Err()
	}
	return env.Program(ast, cel.CostLimit(costLimit), cel.EvalOptions(cel.OptOptimize))
}

var sliceType = reflect.TypeOf([]any{})
