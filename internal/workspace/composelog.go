package workspace

import (
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"

	"github.com/sirupsen/logrus"
)

// compose-go reports soft problems (an unset variable defaulting to blank) through
// logrus. Those go to stderr unless captured; stacks turns them into diagnostics.

var logMu sync.Mutex

type captureHook struct{ msgs []string }

func (h *captureHook) Levels() []logrus.Level {
	return []logrus.Level{logrus.WarnLevel, logrus.ErrorLevel}
}

func (h *captureHook) Fire(e *logrus.Entry) error {
	h.msgs = append(h.msgs, e.Message)
	return nil
}

// captureWarnings runs fn with compose-go's log output captured and returns the
// warnings it logged. Loads are serialized: logrus is global.
func captureWarnings(fn func()) []string {
	logMu.Lock()
	defer logMu.Unlock()
	std := logrus.StandardLogger()
	out, hooks := std.Out, std.ReplaceHooks(logrus.LevelHooks{})
	h := &captureHook{}
	std.AddHook(h)
	std.SetOutput(io.Discard)
	defer func() {
		std.SetOutput(out)
		std.ReplaceHooks(hooks)
	}()
	fn()
	return h.msgs
}

var (
	reInterpEnv  = regexp.MustCompile(`services\.([^.\s]+)\.environment\.([^:\s]+)`)
	reService    = regexp.MustCompile(`service "([^"]+)"`)
	reInterpPath = regexp.MustCompile(`error while interpolating (\S+?):`)
	reVarName    = regexp.MustCompile(`required variable (\S+) is missing`)
	reUnsetVar   = regexp.MustCompile(`The "([^"]+)" variable is not set`)
)

var reNoImage = regexp.MustCompile(`^service "[^"]+" has neither an image nor a build context specified`)

// explain makes order-dependent compose-go errors deterministic. compose-go stops at
// the first service it meets in map order; stacks names them all, in file order.
func (s *Stack) explain(msg string) string {
	if reNoImage.MatchString(msg) {
		var missing []string
		for _, name := range s.ServiceOrder {
			if s.Source.Node("services", name, "image") == nil && s.Source.Node("services", name, "build") == nil {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			msg = fmt.Sprintf("service %q has neither an image nor a build context", missing[0])
			if len(missing) > 1 {
				msg += " (nor do " + strings.Join(missing[1:], ", ") + ")"
			}
			return msg
		}
	}
	return msg
}

// locate pins a compose-go message to a service and line when it names one.
func (s *Stack) locate(msg string) (service string, pos Pos) {
	if m := reInterpEnv.FindStringSubmatch(msg); m != nil && m[2] != "[]" {
		return m[1], s.Source.EnvPos(m[1], m[2])
	}
	if m := reInterpPath.FindStringSubmatch(msg); m != nil {
		// services.app.volumes.[].source: the deepest key before a list index.
		var path []string
		for _, p := range strings.Split(m[1], ".") {
			if p == "[]" {
				break
			}
			path = append(path, p)
		}
		if len(path) >= 2 && path[0] == "services" {
			if v := reVarName.FindStringSubmatch(msg); v != nil && len(path) == 3 && path[2] == "environment" {
				if pos := varPosIn(s, path[1], v[1]); pos.Line > 0 {
					return path[1], pos
				}
			}
			return path[1], s.Source.KeyPos(path...)
		}
		return "", s.Source.KeyPos(path...)
	}
	if m := reService.FindStringSubmatch(msg); m != nil {
		return m[1], s.Source.ServicePos(m[1])
	}
	return "", Pos{}
}

// varPosIn finds the environment entry of a service that references variable name.
func varPosIn(s *Stack, service, name string) Pos {
	n := s.Source.Node("services", service, "environment")
	if n == nil {
		return Pos{}
	}
	for _, item := range n.Content {
		if strings.Contains(item.Value, "${"+name) || strings.Contains(item.Value, "$"+name) {
			return Pos{Line: item.Line, Col: item.Column}
		}
	}
	return Pos{}
}
