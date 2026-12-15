package workspace

import "fmt"

// Level is a finding's severity.
type Level string

const (
	Error Level = "ERROR"
	Warn  Level = "WARN"
	Info  Level = "INFO"
)

// Pos is a 1-based position in a compose file. Line 0 means unknown.
type Pos struct {
	Line int `json:"line"`
	Col  int `json:"col,omitempty"`
}

// Diagnostic is a problem found while loading a stack, before any rule runs.
// Rules produce findings of the same shape in internal/lint.
type Diagnostic struct {
	Level   Level  `json:"level"`
	Rule    string `json:"rule"`
	Stack   string `json:"stack"`
	Service string `json:"service,omitempty"` // empty: the whole stack
	Pos     Pos    `json:"pos"`
	Message string `json:"message"`
	// Fix is set by the lint engine on a finding whose rule carries a fix: the
	// rule and the bindings it fired with. Never serialized.
	Fix any `json:"-"`
}

// String renders the bash-compatible text form: LEVEL stack/service:line rule message.
func (d Diagnostic) String() string {
	where := d.Stack
	if d.Service != "" {
		where += "/" + d.Service
	}
	if d.Pos.Line > 0 {
		where += fmt.Sprintf(":%d", d.Pos.Line)
	}
	return fmt.Sprintf("%s %s %s %s", d.Level, where, d.Rule, d.Message)
}
