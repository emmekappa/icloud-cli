package icloud

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// isolateConfig points HOME to an empty directory. Without an account, a
// command that gets past input validation fails with "no default account
// set" and never opens a connection.
func isolateConfig(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
}

func setFlags(t *testing.T, set func(), reset func()) {
	t.Helper()
	set()
	t.Cleanup(reset)
}

func resetSendFlags() {
	sendToFlag, sendCCFlag, sendBCCFlag, sendSubjectFlag = "", "", "", ""
	sendBodyFlag, sendFileFlag = "", ""
	sendAttachFlag = nil
	replyAllFlag, replyDraftFlag = false, false
	replyMailboxFlag = "INBOX"
}

func resetDraftFlags() {
	draftToFlag, draftCCFlag, draftSubjectFlag, draftBodyFlag, draftFileFlag = "", "", "", "", ""
	draftAttachFlag = nil
	draftClearFlag = false
}

func assertAttachError(t *testing.T, err error, name string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error for a missing attachment")
	}
	if !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), "no default account") {
		t.Fatalf("error = %q, want an attachment error for %s before any account lookup", err, name)
	}
}

func TestMissingAttachmentStopsBeforeConnecting(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.pdf")

	t.Run("send", func(t *testing.T) {
		isolateConfig(t)
		setFlags(t, func() {
			sendToFlag, sendSubjectFlag, sendBodyFlag = "bob@example.com", "s", "b"
			sendAttachFlag = []string{missing}
		}, resetSendFlags)
		assertAttachError(t, runEmailSend(emailSendCmd, nil), "missing.pdf")
	})

	t.Run("reply", func(t *testing.T) {
		isolateConfig(t)
		setFlags(t, func() {
			sendBodyFlag = "b"
			sendAttachFlag = []string{missing}
		}, resetSendFlags)
		assertAttachError(t, runEmailReply(emailReplyCmd, []string{"1"}), "missing.pdf")
	})

	t.Run("reply draft", func(t *testing.T) {
		isolateConfig(t)
		setFlags(t, func() {
			sendBodyFlag = "b"
			replyDraftFlag = true
			sendAttachFlag = []string{missing}
		}, resetSendFlags)
		assertAttachError(t, runEmailReply(emailReplyCmd, []string{"1"}), "missing.pdf")
	})

	t.Run("draft create", func(t *testing.T) {
		isolateConfig(t)
		setFlags(t, func() {
			draftToFlag, draftSubjectFlag = "bob@example.com", "s"
			draftAttachFlag = []string{missing}
		}, resetDraftFlags)
		assertAttachError(t, runDraftCreate(emailDraftCreateCmd, nil), "missing.pdf")
	})

	t.Run("draft update", func(t *testing.T) {
		isolateConfig(t)
		setFlags(t, func() {
			draftAttachFlag = []string{missing}
		}, resetDraftFlags)
		assertAttachError(t, runDraftUpdate(emailDraftUpdateCmd, []string{"1"}), "missing.pdf")
	})
}

func TestSendNeedsContent(t *testing.T) {
	isolateConfig(t)
	setFlags(t, func() {
		sendToFlag, sendSubjectFlag = "bob@example.com", "s"
	}, resetSendFlags)
	err := runEmailSend(emailSendCmd, nil)
	if err == nil || !strings.Contains(err.Error(), "--attach") {
		t.Fatalf("error = %v, want a request for --body, --file or --attach", err)
	}
}

func TestAttachmentFlagsAreRegistered(t *testing.T) {
	cases := []struct {
		cmd   *cobra.Command
		flags []string
	}{
		{emailSendCmd, []string{"attach", "file"}},
		{emailReplyCmd, []string{"attach", "draft", "file", "all"}},
		{emailDraftCreateCmd, []string{"attach", "file"}},
		{emailDraftUpdateCmd, []string{"attach", "clear-attachments", "file"}},
	}
	for _, c := range cases {
		for _, f := range c.flags {
			if c.cmd.Flags().Lookup(f) == nil {
				t.Errorf("%s: flag --%s is not registered", c.cmd.CommandPath(), f)
			}
		}
	}
}
