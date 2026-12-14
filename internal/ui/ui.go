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

// ErrNoTTY: a prompt was needed and there's no terminal to ask on.
var ErrNoTTY = errors.New("needs a terminal to ask (pass --yes to skip the question)")

// ErrAborted: the user backed out of a prompt.
var ErrAborted = errors.New("aborted")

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

// Level colours a line by severity (ERROR, WARN, INFO, or a summary state).
func Level(w io.Writer, level, line string) {
	st := infoStyle
	switch level {
	case "ERROR", "failed":
		st = errStyle
	case "WARN", "warn":
		st = warnStyle
	case "ok":
		st = okStyle
	}
	lipgloss.Fprintln(w, st.Render(line))
}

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
