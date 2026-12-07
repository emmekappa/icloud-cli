package email

import (
	"errors"
	"fmt"

	"github.com/emersion/go-imap/v2"
)

// SentMailbox is the iCloud mailbox that holds sent messages (attribute \Sent).
const SentMailbox = "Sent Messages"

// ErrSaveSent means the message was delivered over SMTP but the copy in
// SentMailbox could not be saved. The send itself succeeded.
var ErrSaveSent = errors.New("email sent but failed to save a copy in " + SentMailbox)

// saveToSent appends the raw RFC822 message to SentMailbox, flagged as seen.
// iCloud does not keep a copy of messages submitted over SMTP by external
// clients, so without this a sent email never shows up among the sent ones.
func (c *Client) saveToSent(msg []byte) error {
	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return err
	}
	defer imapClient.Close()

	appendCmd := imapClient.Append(SentMailbox, int64(len(msg)), &imap.AppendOptions{
		Flags: []imap.Flag{imap.FlagSeen},
	})
	if _, err := appendCmd.Write(msg); err != nil {
		appendCmd.Close()
		return fmt.Errorf("failed to write message: %w", err)
	}
	if err := appendCmd.Close(); err != nil {
		return fmt.Errorf("failed to finish message: %w", err)
	}
	if _, err := appendCmd.Wait(); err != nil {
		return fmt.Errorf("failed to append message: %w", err)
	}
	return nil
}
