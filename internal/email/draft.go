package email

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

const DraftsMailbox = "Drafts"

type DraftOptions struct {
	To       []string
	CC       []string
	Subject  string
	Body     string
	HTMLBody string
	// BodyFile replaces Body. A file with the .html extension gives an HTML body.
	BodyFile string
	// Attachments are file paths. Each file becomes one attachment part.
	Attachments []string

	// InReplyTo and References hold message IDs without angle brackets.
	// Set them to make the draft a reply in the original thread.
	InReplyTo  string
	References []string
}

// CreateDraft saves a new draft in DraftsMailbox and returns its UID.
func (c *Client) CreateDraft(opts DraftOptions) (uint32, error) {
	msg, messageID, err := c.buildDraft(opts)
	if err != nil {
		return 0, err
	}

	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return 0, err
	}
	defer imapClient.Close()

	return appendDraft(imapClient, msg, messageID)
}

func (c *Client) buildDraft(opts DraftOptions) ([]byte, string, error) {
	text, html, err := resolveBody(opts.Body, opts.BodyFile)
	if err != nil {
		return nil, "", err
	}
	if opts.BodyFile == "" && opts.HTMLBody != "" {
		html = opts.HTMLBody
	}
	attachments, err := LoadAttachments(opts.Attachments)
	if err != nil {
		return nil, "", err
	}

	m := composition{
		From:        c.email,
		To:          opts.To,
		CC:          opts.CC,
		Subject:     opts.Subject,
		Text:        text,
		HTML:        html,
		InReplyTo:   opts.InReplyTo,
		References:  opts.References,
		Attachments: attachments,
		Draft:       true,
	}
	return m.build()
}

func (c *Client) ListDrafts(limit uint32) ([]Email, error) {
	return c.ListEmails(DraftsMailbox, limit)
}

func (c *Client) GetDraft(uid uint32) (*Email, error) {
	return c.GetEmail(DraftsMailbox, uid)
}

// UpdateDraft replaces a draft with an updated copy and returns the UID of
// the new copy. Fields that upd leaves empty keep their stored values,
// including the threading headers and the attachments. The new copy is saved
// before the old draft is deleted.
func (c *Client) UpdateDraft(uid uint32, upd DraftUpdate) (uint32, error) {
	if err := ValidateAttachments(upd.Attachments); err != nil {
		return 0, err
	}
	if upd.BodyFile != "" {
		if _, err := os.Stat(upd.BodyFile); err != nil {
			return 0, fmt.Errorf("failed to read body file: %w", err)
		}
	}

	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return 0, err
	}
	defer imapClient.Close()

	if _, err := imapClient.Select(DraftsMailbox, nil).Wait(); err != nil {
		return 0, fmt.Errorf("failed to select Drafts mailbox: %w", err)
	}

	raw, err := fetchRaw(imapClient, uid)
	if err != nil {
		return 0, err
	}

	msg, messageID, err := applyDraftUpdate(raw, upd, c.email)
	if err != nil {
		return 0, err
	}

	newUID, err := appendDraft(imapClient, msg, messageID)
	if err != nil {
		return 0, err
	}

	if err := deleteUID(imapClient, uid); err != nil {
		return newUID, fmt.Errorf("new draft saved (UID %d) but failed to delete the old draft: %w", newUID, err)
	}

	return newUID, nil
}

func (c *Client) DeleteDraft(uid uint32) error {
	return c.deleteDraftPermanently(uid)
}

func (c *Client) deleteDraftPermanently(uid uint32) error {
	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return err
	}
	defer imapClient.Close()

	if _, err := imapClient.Select(DraftsMailbox, nil).Wait(); err != nil {
		return fmt.Errorf("failed to select Drafts mailbox: %w", err)
	}

	return deleteUID(imapClient, uid)
}

// SendDraft sends the stored draft as it is: body, attachments and threading
// headers do not change. Then it deletes the draft.
func (c *Client) SendDraft(uid uint32) error {
	raw, err := c.fetchDraftRaw(uid)
	if err != nil {
		return fmt.Errorf("failed to get draft: %w", err)
	}

	msg, rcpts, err := prepareDraftForSend(raw)
	if err != nil {
		return err
	}

	sendErr := c.sendRaw(msg, rcpts)
	if sendErr != nil && !errors.Is(sendErr, ErrSaveSent) {
		return fmt.Errorf("failed to send draft: %w", sendErr)
	}

	if err := c.deleteDraftPermanently(uid); err != nil {
		return fmt.Errorf("email sent but failed to delete draft: %w", err)
	}

	return sendErr
}

func (c *Client) fetchDraftRaw(uid uint32) ([]byte, error) {
	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return nil, err
	}
	defer imapClient.Close()

	if _, err := imapClient.Select(DraftsMailbox, nil).Wait(); err != nil {
		return nil, fmt.Errorf("failed to select Drafts mailbox: %w", err)
	}
	return fetchRaw(imapClient, uid)
}

// fetchRaw returns the full raw message with the given UID from the selected
// mailbox. It does not set the \Seen flag.
func fetchRaw(imapClient *imapclient.Client, uid uint32) ([]byte, error) {
	var uidSet imap.UIDSet
	uidSet.AddNum(imap.UID(uid))

	fetchCmd := imapClient.Fetch(uidSet, &imap.FetchOptions{
		UID: true,
		BodySection: []*imap.FetchItemBodySection{
			{Specifier: imap.PartSpecifierNone, Peek: true},
		},
	})

	var raw []byte
	if msg := fetchCmd.Next(); msg != nil {
		for {
			item := msg.Next()
			if item == nil {
				break
			}
			if data, ok := item.(imapclient.FetchItemDataBodySection); ok {
				b, err := io.ReadAll(data.Literal)
				if err != nil {
					fetchCmd.Close()
					return nil, fmt.Errorf("failed to read message %d: %w", uid, err)
				}
				raw = b
			}
		}
	}
	if err := fetchCmd.Close(); err != nil {
		return nil, fmt.Errorf("failed to fetch message %d: %w", uid, err)
	}
	if raw == nil {
		return nil, fmt.Errorf("message with UID %d not found", uid)
	}
	return raw, nil
}

// appendDraft saves msg in DraftsMailbox and returns its UID. It uses the
// APPENDUID response when the server sends one. Otherwise it searches the
// draft by its Message-ID.
func appendDraft(imapClient *imapclient.Client, msg []byte, messageID string) (uint32, error) {
	appendCmd := imapClient.Append(DraftsMailbox, int64(len(msg)), &imap.AppendOptions{
		Flags: []imap.Flag{imap.FlagSeen, imap.FlagDraft},
	})
	if _, err := appendCmd.Write(msg); err != nil {
		appendCmd.Close()
		return 0, fmt.Errorf("failed to write draft message: %w", err)
	}
	if err := appendCmd.Close(); err != nil {
		return 0, fmt.Errorf("failed to append draft: %w", err)
	}
	data, err := appendCmd.Wait()
	if err != nil {
		return 0, fmt.Errorf("failed to append draft: %w", err)
	}
	if data != nil && data.UID != 0 {
		return uint32(data.UID), nil
	}

	return findUIDByMessageID(imapClient, DraftsMailbox, messageID)
}

func findUIDByMessageID(imapClient *imapclient.Client, mailbox, messageID string) (uint32, error) {
	if _, err := imapClient.Select(mailbox, nil).Wait(); err != nil {
		return 0, fmt.Errorf("failed to select mailbox %s: %w", mailbox, err)
	}
	searchData, err := imapClient.UIDSearch(&imap.SearchCriteria{
		Header: []imap.SearchCriteriaHeaderField{{Key: "Message-ID", Value: messageID}},
	}, nil).Wait()
	if err != nil {
		return 0, fmt.Errorf("failed to find the new draft: %w", err)
	}
	var newest imap.UID
	for _, uid := range searchData.AllUIDs() {
		if uid > newest {
			newest = uid
		}
	}
	return uint32(newest), nil
}

// deleteUID permanently deletes one message from the selected mailbox. With
// UIDPLUS, only that message is expunged.
func deleteUID(imapClient *imapclient.Client, uid uint32) error {
	var uidSet imap.UIDSet
	uidSet.AddNum(imap.UID(uid))

	storeCmd := imapClient.Store(uidSet, &imap.StoreFlags{
		Op:    imap.StoreFlagsAdd,
		Flags: []imap.Flag{imap.FlagDeleted},
	}, nil)
	if err := storeCmd.Close(); err != nil {
		return fmt.Errorf("failed to mark draft for deletion: %w", err)
	}

	expunge := imapClient.Expunge
	if imapClient.Caps().Has(imap.CapUIDPlus) {
		expunge = func() *imapclient.ExpungeCommand { return imapClient.UIDExpunge(uidSet) }
	}
	if err := expunge().Close(); err != nil {
		return fmt.Errorf("failed to expunge: %w", err)
	}

	return nil
}
