// Package ui is every prompt and every table, in-process: huh for prompts, lipgloss
// for tables and colour. Without a terminal, prompts fail closed with ErrNoTTY,
// never a silent default.
package ui

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"golang.org/x/term"
)

// Error categories form a stacks -> ui -> specific UI error chain.
var (
	// ErrStacks is the root category for stacks errors.
	ErrStacks = errors.New("stacks")
	// ErrUI identifies errors from interactive UI operations.
	ErrUI = fmt.Errorf("%w: ui", ErrStacks)
	// ErrNoTTY means a prompt needs a terminal; pass --yes to skip the question.
	ErrNoTTY = fmt.Errorf("%w: needs a terminal to ask (pass --yes to skip the question)", ErrUI)
	// ErrAborted means the user backed out of a prompt. It also matches huh's sentinel.
	ErrAborted = fmt.Errorf("%w: %w", ErrUI, huh.ErrUserAborted)
)

// Level is a supported output severity or result state.
type Level uint8

const (
	// LevelUnset is for lines that should be printed without severity styling.
	LevelUnset Level = iota
	// LevelInfo, LevelWarn and LevelError are lint severities.
	LevelInfo
	LevelWarn
	LevelError
	// LevelOK and LevelFailed are command result states.
	LevelOK
	LevelFailed
	// LevelWarnState is a non-failing command result state.
	LevelWarnState
)

// Interactive reports whether stdin and stderr are terminals. Tests may override it.
var Interactive = func() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
}

func run(f interface{ Run() error }) error {
	if !Interactive() {
		return ErrNoTTY
	}
	if err := f.Run(); err != nil {
		if errors.Is(err, huh.ErrUserAborted) {
			return ErrAborted
		}
		return err
	}
	return nil
}

// Confirm asks a yes/no question; the default is no.
func Confirm(title string) (bool, error) {
	var ok bool
	err := run(huh.NewConfirm().Title(title).Value(&ok))
	return ok, err
}

// Choose picks one option.
func Choose(title string, options ...string) (string, error) {
	var v string
	err := run(huh.NewSelect[string]().Title(title).Options(huh.NewOptions(options...)...).Value(&v))
	return v, err
}

// ChooseMany picks any number of options.
func ChooseMany(title string, options ...string) ([]string, error) {
	var v []string
	err := run(huh.NewMultiSelect[string]().Title(title).Options(huh.NewOptions(options...)...).Value(&v))
	return v, err
}

// ChooseAll is ChooseMany with every option ticked to start: enter takes them all.
func ChooseAll(title string, options ...string) ([]string, error) {
	var v []string
	opts := huh.NewOptions(options...)
	for i := range opts {
		opts[i] = opts[i].Selected(true)
	}
	err := run(huh.NewMultiSelect[string]().Title(title).Options(opts...).Value(&v))
	return v, err
}

// Input asks for a line, with a default shown as a placeholder and used on Enter.
func Input(title, def string) (string, error) {
	var v string
	err := run(huh.NewInput().Title(title).Placeholder(def).Value(&v))
	if err == nil && v == "" {
		v = def
	}
	return v, err
}

var (
	errStyle  = lipgloss.NewStyle().Foreground(lipgloss.Red)
	warnStyle = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	infoStyle = lipgloss.NewStyle().Faint(true)
	okStyle   = lipgloss.NewStyle().Foreground(lipgloss.Green)
	headStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("212"))
	boldStyle = lipgloss.NewStyle().Bold(true)
)

// PrintLevel colours a line by supported severity or result state.
func PrintLevel(w io.Writer, level Level, line string) {
	st := infoStyle
	switch level {
	case LevelError, LevelFailed:
		st = errStyle
	case LevelWarn, LevelWarnState:
		st = warnStyle
	case LevelOK:
		st = okStyle
	}
	lipgloss.Fprintln(w, st.Render(line))
}

// Styled renders s in a level's colour, for building a line from parts.
func Styled(level Level, s string) string {
	switch level {
	case LevelError, LevelFailed:
		return errStyle.Render(s)
	case LevelWarn, LevelWarnState:
		return warnStyle.Render(s)
	case LevelOK:
		return okStyle.Render(s)
	case LevelInfo:
		return infoStyle.Render(s)
	}
	return s
}

// Strong renders s bold.
func Strong(s string) string { return boldStyle.Render(s) }

// Println prints a line built from Styled parts; colour is dropped where the
// writer isn't a terminal.
func Println(w io.Writer, line string) { lipgloss.Fprintln(w, line) }

// Heading prints "== name" the way bash's gum style did.
func Heading(w io.Writer, s string) { lipgloss.Fprintln(w, headStyle.Render(s)) }

// Bold prints a bold line.
func Bold(w io.Writer, s string) { lipgloss.Fprintln(w, boldStyle.Render(s)) }

// Table prints rows under headers: a rounded lipgloss table on a terminal, tab
// separated text otherwise (so scripts and tests can parse it).
func Table(w io.Writer, headers []string, rows [][]string) {
	if f, ok := w.(*os.File); !ok || !term.IsTerminal(int(f.Fd())) {
		fmt.Fprintln(w, strings.Join(headers, "\t"))
		for _, r := range rows {
			fmt.Fprintln(w, strings.Join(r, "\t"))
		}
		return
	}
	t := table.New().Border(lipgloss.RoundedBorder()).Headers(headers...).Rows(rows...).
		StyleFunc(func(row, col int) lipgloss.Style {
			if row == table.HeaderRow {
				return boldStyle.Padding(0, 1)
			}
			return lipgloss.NewStyle().Padding(0, 1)
		})
	lipgloss.Fprintln(w, t.String())
}
