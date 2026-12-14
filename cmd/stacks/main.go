// Command stacks lints and runs a directory of docker compose stacks.
package main

import (
	"context"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"

	"charm.land/fang/v2"
	"github.com/zblach/stacks/internal/commands"
)

// stamped is set by the release build (-X main.stamped=0.2.0).
var stamped string

func version() string {
	if stamped != "" {
		return stamped
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return strings.TrimPrefix(bi.Main.Version, "v")
	}
	return "dev"
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	err := fang.Execute(ctx, commands.NewRoot(version()),
		fang.WithVersion(version()),
		fang.WithErrorHandler(func(w io.Writer, s fang.Styles, err error) {
			if !commands.Quiet(err) { // lint and friends have already said why
				fang.DefaultErrorHandler(w, s, err)
			}
		}))
	os.Exit(commands.ExitCode(err))
}
