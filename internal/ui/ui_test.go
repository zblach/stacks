package ui

import (
	"errors"
	"testing"

	"charm.land/huh/v2"
)

func TestPromptErrorsWrapTheirCategories(t *testing.T) {
	if !errors.Is(ErrNoTTY, ErrUI) || !errors.Is(ErrNoTTY, ErrStacks) {
		t.Fatal("ErrNoTTY must match both its UI category and the stacks root")
	}
	if !errors.Is(ErrAborted, ErrUI) || !errors.Is(ErrAborted, ErrStacks) {
		t.Fatal("ErrAborted must match both its UI category and the stacks root")
	}
	if !errors.Is(ErrAborted, huh.ErrUserAborted) {
		t.Fatal("ErrAborted must preserve huh's cancellation sentinel")
	}
}
