package icloud

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jingkaihe/icloud-cli/internal/email"
)

func TestDeleteError(t *testing.T) {
	t.Run("no trash mailbox", func(t *testing.T) {
		cause := fmt.Errorf("%w: details", email.ErrNoTrashMailbox)
		err := deleteError(cause, 42, "Sent Messages")
		if !errors.Is(err, email.ErrNoTrashMailbox) {
			t.Errorf("err = %v, want it to wrap ErrNoTrashMailbox", err)
		}
		// Without -m, "email move" uses INBOX and moves a different email.
		want := `icloud email move 42 -m "Sent Messages" -d <mailbox>`
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to contain %q", err, want)
		}
	})

	t.Run("other error", func(t *testing.T) {
		err := deleteError(errors.New("boom"), 42, "INBOX")
		if strings.Contains(err.Error(), "email move") {
			t.Errorf("err = %q, want no move hint", err)
		}
	})
}
