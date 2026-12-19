package email

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

func (c *Client) ListMailboxes() ([]Mailbox, error) {
	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return nil, err
	}
	defer imapClient.Close()

	listCmd := imapClient.List("", "*", nil)
	mailboxes := []Mailbox{}

	for {
		data := listCmd.Next()
		if data == nil {
			break
		}

		attrs := make([]string, 0)
		for _, a := range data.Attrs {
			attrs = append(attrs, string(a))
		}

		mailbox := Mailbox{
			Name:       data.Mailbox,
			Delimiter:  string(data.Delim),
			Attributes: strings.Join(attrs, ", "),
		}
		mailboxes = append(mailboxes, mailbox)
	}

	if err := listCmd.Close(); err != nil {
		return nil, fmt.Errorf("failed to close list command: %w", err)
	}

	return mailboxes, nil
}

func (c *Client) ListEmails(mailbox string, limit uint32) ([]Email, error) {
	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return nil, err
	}
	defer imapClient.Close()

	selectCmd := imapClient.Select(mailbox, nil)
	selectData, err := selectCmd.Wait()
	if err != nil {
		return nil, fmt.Errorf("failed to select mailbox %s: %w", mailbox, err)
	}

	if selectData.NumMessages == 0 {
		return []Email{}, nil
	}

	start := uint32(1)
	if selectData.NumMessages > limit {
		start = selectData.NumMessages - limit + 1
	}

	var seqSet imap.SeqSet
	seqSet.AddRange(start, selectData.NumMessages)

	fetchOptions := &imap.FetchOptions{
		UID:         true,
		Flags:       true,
		Envelope:    true,
		BodySection: []*imap.FetchItemBodySection{},
	}

	fetchCmd := imapClient.Fetch(seqSet, fetchOptions)
	emails := []Email{}

	for {
		msg := fetchCmd.Next()
		if msg == nil {
			break
		}

		email := c.parseMessage(msg, mailbox)
		emails = append(emails, email)
	}

	if err := fetchCmd.Close(); err != nil {
		return nil, fmt.Errorf("failed to close fetch command: %w", err)
	}

	for i, j := 0, len(emails)-1; i < j; i, j = i+1, j-1 {
		emails[i], emails[j] = emails[j], emails[i]
	}

	return emails, nil
}

func (c *Client) GetEmail(mailbox string, uid uint32) (*Email, error) {
	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return nil, err
	}
	defer imapClient.Close()

	if _, err := imapClient.Select(mailbox, nil).Wait(); err != nil {
		return nil, fmt.Errorf("failed to select mailbox %s: %w", mailbox, err)
	}

	var uidSet imap.UIDSet
	uidSet.AddNum(imap.UID(uid))

	fetchOptions := &imap.FetchOptions{
		UID:      true,
		Flags:    true,
		Envelope: true,
		BodySection: []*imap.FetchItemBodySection{
			{Specifier: imap.PartSpecifierNone, Peek: true},
		},
	}

	fetchCmd := imapClient.Fetch(uidSet, fetchOptions)
	msg := fetchCmd.Next()
	if msg == nil {
		if err := fetchCmd.Close(); err != nil {
			return nil, fmt.Errorf("failed to close fetch command: %w", err)
		}
		return nil, fmt.Errorf("email with UID %d not found in %s", uid, mailbox)
	}

	email := c.parseMessageWithBody(msg, mailbox, uid)

	if err := fetchCmd.Close(); err != nil {
		return nil, fmt.Errorf("failed to close fetch command: %w", err)
	}

	return &email, nil
}

func (c *Client) SearchEmails(mailbox string, criteria *imap.SearchCriteria, limit uint32) ([]Email, error) {
	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return nil, err
	}
	defer imapClient.Close()

	if _, err := imapClient.Select(mailbox, nil).Wait(); err != nil {
		return nil, fmt.Errorf("failed to select mailbox %s: %w", mailbox, err)
	}

	searchCmd := imapClient.Search(criteria, nil)
	searchData, err := searchCmd.Wait()
	if err != nil {
		return nil, fmt.Errorf("search failed: %w", err)
	}

	if len(searchData.AllSeqNums()) == 0 {
		return []Email{}, nil
	}

	seqNums := searchData.AllSeqNums()
	if uint32(len(seqNums)) > limit {
		seqNums = seqNums[len(seqNums)-int(limit):]
	}

	var seqSet imap.SeqSet
	for _, n := range seqNums {
		seqSet.AddNum(n)
	}

	fetchOptions := &imap.FetchOptions{
		UID:         true,
		Flags:       true,
		Envelope:    true,
		BodySection: []*imap.FetchItemBodySection{},
	}

	fetchCmd := imapClient.Fetch(seqSet, fetchOptions)
	emails := []Email{}

	for {
		msg := fetchCmd.Next()
		if msg == nil {
			break
		}

		email := c.parseMessage(msg, mailbox)
		emails = append(emails, email)
	}

	if err := fetchCmd.Close(); err != nil {
		return nil, fmt.Errorf("failed to close fetch command: %w", err)
	}

	for i, j := 0, len(emails)-1; i < j; i, j = i+1, j-1 {
		emails[i], emails[j] = emails[j], emails[i]
	}

	return emails, nil
}

// MoveEmail moves one email from sourceMailbox to destMailbox.
func (c *Client) MoveEmail(sourceMailbox string, uid uint32, destMailbox string) error {
	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return err
	}
	defer imapClient.Close()

	if _, err := imapClient.Select(sourceMailbox, nil).Wait(); err != nil {
		return fmt.Errorf("failed to select mailbox %s: %w", sourceMailbox, err)
	}

	return moveUID(imapClient, uid, destMailbox)
}

// DeleteEmail moves one email to the trash mailbox and returns the name of
// that mailbox (on iCloud: "Deleted Messages").
func (c *Client) DeleteEmail(mailbox string, uid uint32) (string, error) {
	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return "", err
	}
	defer imapClient.Close()

	return moveToTrash(imapClient, mailbox, uid)
}

// moveToTrash finds the trash mailbox and moves one email from mailbox to it.
func moveToTrash(imapClient *imapclient.Client, mailbox string, uid uint32) (string, error) {
	trash, err := findTrashMailbox(imapClient)
	if err != nil {
		return "", err
	}
	if strings.EqualFold(mailbox, trash) {
		return "", fmt.Errorf("email %d is already in %s", uid, trash)
	}

	if _, err := imapClient.Select(mailbox, nil).Wait(); err != nil {
		return "", fmt.Errorf("failed to select mailbox %s: %w", mailbox, err)
	}
	if err := moveUID(imapClient, uid, trash); err != nil {
		return "", err
	}
	return trash, nil
}

// trashNames are the names to try, in order, when no mailbox has the \Trash
// special-use attribute (RFC 6154).
var trashNames = []string{"Deleted Messages", "Trash"}

// ErrNoTrashMailbox is returned when no mailbox is the trash. The email
// stays where it is.
var ErrNoTrashMailbox = errors.New("no trash mailbox found")

// findTrashMailbox returns the name of the trash mailbox.
func findTrashMailbox(imapClient *imapclient.Client) (string, error) {
	list, err := imapClient.List("", "*", trashListOptions(imapClient.Caps())).Collect()
	if err != nil {
		return "", fmt.Errorf("failed to list mailboxes: %w", err)
	}
	return pickTrashMailbox(list)
}

// trashListOptions asks for the special-use attributes only when the server
// has SPECIAL-USE and LIST-EXTENDED. iCloud has neither and answers BAD to
// LIST RETURN (SPECIAL-USE), but its plain LIST returns \Trash on
// "Deleted Messages".
func trashListOptions(caps imap.CapSet) *imap.ListOptions {
	if caps.Has(imap.CapSpecialUse) && caps.Has(imap.CapListExtended) {
		return &imap.ListOptions{ReturnSpecialUse: true}
	}
	return nil
}

// pickTrashMailbox returns the first selectable mailbox with the \Trash
// attribute. If no mailbox has it, it returns the first mailbox whose name
// matches trashNames. "Deleted Items" is a normal folder on iCloud, so it is
// not in trashNames.
func pickTrashMailbox(list []*imap.ListData) (string, error) {
	selectable := func(d *imap.ListData) bool { return !hasMailboxAttr(d, imap.MailboxAttrNoSelect) }

	for _, d := range list {
		if hasMailboxAttr(d, imap.MailboxAttrTrash) && selectable(d) {
			return d.Mailbox, nil
		}
	}
	for _, name := range trashNames {
		for _, d := range list {
			if strings.EqualFold(d.Mailbox, name) && selectable(d) {
				return d.Mailbox, nil
			}
		}
	}
	quoted := make([]string, len(trashNames))
	for i, name := range trashNames {
		quoted[i] = strconv.Quote(name)
	}
	return "", fmt.Errorf(`%w: no mailbox has the \Trash attribute or the name %s`, ErrNoTrashMailbox, strings.Join(quoted, " or "))
}

func hasMailboxAttr(d *imap.ListData, attr imap.MailboxAttr) bool {
	for _, a := range d.Attrs {
		if strings.EqualFold(string(a), string(attr)) {
			return true
		}
	}
	return false
}

// moveUID moves one message from the selected mailbox to dest.
//
// With MOVE (RFC 6851), the server moves the message in one command. Without
// MOVE (iCloud), moveUID sends UID COPY, waits for the result, and only then
// deletes the source message with deleteUID.
//
// Do not use the imapclient.Client.Move fallback for servers without MOVE: it
// sends COPY, STORE and EXPUNGE without waiting for COPY, so the server
// deletes the message also when COPY fails (for example, a missing mailbox).
// See https://github.com/emersion/go-imap/issues/809.
func moveUID(imapClient *imapclient.Client, uid uint32, dest string) error {
	uidSet := imap.UIDSetNum(imap.UID(uid))

	if imapClient.Caps().Has(imap.CapMove) {
		if _, err := imapClient.Move(uidSet, dest).Wait(); err != nil {
			return fmt.Errorf("failed to move email to %s: %w", dest, err)
		}
		return nil
	}

	if _, err := imapClient.Copy(uidSet, dest).Wait(); err != nil {
		return fmt.Errorf("failed to copy email to %s: %w", dest, err)
	}
	return deleteUID(imapClient, uid)
}

// deleteUID permanently deletes one message from the selected mailbox. With
// UIDPLUS (iCloud has it), UID EXPUNGE removes only that message. Without
// UIDPLUS, a plain EXPUNGE also removes other messages that have the \Deleted
// flag in the mailbox.
func deleteUID(imapClient *imapclient.Client, uid uint32) error {
	uidSet := imap.UIDSetNum(imap.UID(uid))

	storeCmd := imapClient.Store(uidSet, &imap.StoreFlags{
		Op:     imap.StoreFlagsAdd,
		Silent: true,
		Flags:  []imap.Flag{imap.FlagDeleted},
	}, nil)
	if err := storeCmd.Close(); err != nil {
		return fmt.Errorf("failed to mark message for deletion: %w", err)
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

func (c *Client) MarkEmail(mailbox string, uid uint32, seen bool) error {
	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return err
	}
	defer imapClient.Close()

	if _, err := imapClient.Select(mailbox, nil).Wait(); err != nil {
		return fmt.Errorf("failed to select mailbox %s: %w", mailbox, err)
	}

	var uidSet imap.UIDSet
	uidSet.AddNum(imap.UID(uid))

	op := imap.StoreFlagsAdd
	if !seen {
		op = imap.StoreFlagsDel
	}

	storeCmd := imapClient.Store(uidSet, &imap.StoreFlags{
		Op:    op,
		Flags: []imap.Flag{imap.FlagSeen},
	}, nil)
	if err := storeCmd.Close(); err != nil {
		return fmt.Errorf("failed to update seen flag: %w", err)
	}

	return nil
}

func (c *Client) FlagEmail(mailbox string, uid uint32, flagged bool) error {
	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return err
	}
	defer imapClient.Close()

	if _, err := imapClient.Select(mailbox, nil).Wait(); err != nil {
		return fmt.Errorf("failed to select mailbox %s: %w", mailbox, err)
	}

	var uidSet imap.UIDSet
	uidSet.AddNum(imap.UID(uid))

	op := imap.StoreFlagsAdd
	if !flagged {
		op = imap.StoreFlagsDel
	}

	storeCmd := imapClient.Store(uidSet, &imap.StoreFlags{
		Op:    op,
		Flags: []imap.Flag{imap.FlagFlagged},
	}, nil)
	if err := storeCmd.Close(); err != nil {
		return fmt.Errorf("failed to update flagged flag: %w", err)
	}

	return nil
}

func (c *Client) parseMessage(msg *imapclient.FetchMessageData, mailbox string) Email {
	email := Email{Mailbox: mailbox}

	for {
		item := msg.Next()
		if item == nil {
			break
		}

		switch data := item.(type) {
		case imapclient.FetchItemDataUID:
			email.UID = uint32(data.UID)
		case imapclient.FetchItemDataFlags:
			for _, flag := range data.Flags {
				switch flag {
				case imap.FlagSeen:
					email.Seen = true
				case imap.FlagFlagged:
					email.Flagged = true
				case imap.FlagAnswered:
					email.Answered = true
				}
			}
		case imapclient.FetchItemDataEnvelope:
			email.MessageID = data.Envelope.MessageID
			email.Subject = data.Envelope.Subject
			email.Date = data.Envelope.Date
			if len(data.Envelope.InReplyTo) > 0 {
				email.InReplyTo = data.Envelope.InReplyTo[0]
			}
			email.From = convertAddresses(data.Envelope.From)
			email.To = convertAddresses(data.Envelope.To)
			email.CC = convertAddresses(data.Envelope.Cc)
			email.BCC = convertAddresses(data.Envelope.Bcc)
		}
	}

	return email
}

func (c *Client) parseMessageWithBody(msg *imapclient.FetchMessageData, mailbox string, uid uint32) Email {
	email := Email{Mailbox: mailbox}
	var rawBody []byte

	for {
		item := msg.Next()
		if item == nil {
			break
		}

		switch data := item.(type) {
		case imapclient.FetchItemDataUID:
			email.UID = uint32(data.UID)
		case imapclient.FetchItemDataFlags:
			for _, flag := range data.Flags {
				switch flag {
				case imap.FlagSeen:
					email.Seen = true
				case imap.FlagFlagged:
					email.Flagged = true
				case imap.FlagAnswered:
					email.Answered = true
				}
			}
		case imapclient.FetchItemDataEnvelope:
			email.MessageID = data.Envelope.MessageID
			email.Subject = data.Envelope.Subject
			email.Date = data.Envelope.Date
			if len(data.Envelope.InReplyTo) > 0 {
				email.InReplyTo = data.Envelope.InReplyTo[0]
			}
			email.From = convertAddresses(data.Envelope.From)
			email.To = convertAddresses(data.Envelope.To)
			email.CC = convertAddresses(data.Envelope.Cc)
			email.BCC = convertAddresses(data.Envelope.Bcc)
		case imapclient.FetchItemDataBodySection:
			rawBody, _ = io.ReadAll(data.Literal)
		}
	}

	if len(rawBody) > 0 {
		email.References = headerReferences(rawBody)
		textBody, htmlBody, attachments, err := ParseMIMEMessage(rawBody, mailbox, uid)
		if err == nil {
			email.Body = textBody
			email.HTMLBody = htmlBody
			email.Attachments = attachments
		} else {
			email.Body = string(rawBody)
		}
	}

	return email
}

func convertAddresses(addrs []imap.Address) []Address {
	result := make([]Address, 0, len(addrs))
	for _, a := range addrs {
		addr := Address{
			Name:    a.Name,
			Address: a.Addr(),
		}
		result = append(result, addr)
	}
	return result
}

func ParseSearchQuery(query string) (*imap.SearchCriteria, error) {
	criteria := &imap.SearchCriteria{}
	parts := strings.Fields(query)

	for _, part := range parts {
		switch {
		case strings.HasPrefix(strings.ToUpper(part), "FROM:"):
			criteria.Header = append(criteria.Header, imap.SearchCriteriaHeaderField{
				Key:   "From",
				Value: strings.TrimPrefix(part, "FROM:"),
			})
		case strings.HasPrefix(strings.ToUpper(part), "TO:"):
			criteria.Header = append(criteria.Header, imap.SearchCriteriaHeaderField{
				Key:   "To",
				Value: strings.TrimPrefix(part, "TO:"),
			})
		case strings.HasPrefix(strings.ToUpper(part), "SUBJECT:"):
			criteria.Header = append(criteria.Header, imap.SearchCriteriaHeaderField{
				Key:   "Subject",
				Value: strings.TrimPrefix(part, "SUBJECT:"),
			})
		case strings.HasPrefix(strings.ToUpper(part), "BODY:"):
			criteria.Body = append(criteria.Body, strings.TrimPrefix(part, "BODY:"))
		case strings.HasPrefix(strings.ToUpper(part), "SINCE:"):
			dateStr := strings.TrimPrefix(part, "SINCE:")
			t, err := time.Parse("2006-01-02", dateStr)
			if err != nil {
				return nil, fmt.Errorf("invalid date format for SINCE: %s (use YYYY-MM-DD)", dateStr)
			}
			criteria.Since = t
		case strings.HasPrefix(strings.ToUpper(part), "BEFORE:"):
			dateStr := strings.TrimPrefix(part, "BEFORE:")
			t, err := time.Parse("2006-01-02", dateStr)
			if err != nil {
				return nil, fmt.Errorf("invalid date format for BEFORE: %s (use YYYY-MM-DD)", dateStr)
			}
			criteria.Before = t
		case strings.ToUpper(part) == "UNSEEN":
			criteria.NotFlag = append(criteria.NotFlag, imap.FlagSeen)
		case strings.ToUpper(part) == "FLAGGED":
			criteria.Flag = append(criteria.Flag, imap.FlagFlagged)
		default:
			criteria.Body = append(criteria.Body, part)
		}
	}

	return criteria, nil
}

func (c *Client) GetEmailByMessageID(mailbox, messageID string) (*Email, error) {
	imapClient, err := c.ConnectIMAP()
	if err != nil {
		return nil, err
	}
	defer imapClient.Close()

	if _, err := imapClient.Select(mailbox, nil).Wait(); err != nil {
		return nil, fmt.Errorf("failed to select mailbox %s: %w", mailbox, err)
	}

	criteria := &imap.SearchCriteria{
		Header: []imap.SearchCriteriaHeaderField{
			{Key: "Message-ID", Value: messageID},
		},
	}

	searchCmd := imapClient.Search(criteria, nil)
	searchData, err := searchCmd.Wait()
	if err != nil {
		return nil, fmt.Errorf("search failed: %w", err)
	}

	seqNums := searchData.AllSeqNums()
	if len(seqNums) == 0 {
		return nil, fmt.Errorf("email with Message-ID %s not found in %s", messageID, mailbox)
	}

	var seqSet imap.SeqSet
	seqSet.AddNum(seqNums[0])

	uidFetchOptions := &imap.FetchOptions{UID: true}
	uidFetchCmd := imapClient.Fetch(seqSet, uidFetchOptions)
	uidMsg := uidFetchCmd.Next()
	if uidMsg == nil {
		uidFetchCmd.Close()
		return nil, fmt.Errorf("email with Message-ID %s not found", messageID)
	}

	var uid uint32
	for {
		item := uidMsg.Next()
		if item == nil {
			break
		}
		if uidData, ok := item.(imapclient.FetchItemDataUID); ok {
			uid = uint32(uidData.UID)
			break
		}
	}
	uidFetchCmd.Close()

	if uid == 0 {
		return nil, fmt.Errorf("could not determine UID for email with Message-ID %s", messageID)
	}

	var uidSet imap.UIDSet
	uidSet.AddNum(imap.UID(uid))

	fetchOptions := &imap.FetchOptions{
		UID:      true,
		Flags:    true,
		Envelope: true,
		BodySection: []*imap.FetchItemBodySection{
			{Specifier: imap.PartSpecifierNone, Peek: true},
		},
	}

	fetchCmd := imapClient.Fetch(uidSet, fetchOptions)
	msg := fetchCmd.Next()
	if msg == nil {
		if err := fetchCmd.Close(); err != nil {
			return nil, fmt.Errorf("failed to close fetch command: %w", err)
		}
		return nil, fmt.Errorf("email with Message-ID %s not found", messageID)
	}

	email := c.parseMessageWithBody(msg, mailbox, uid)

	if err := fetchCmd.Close(); err != nil {
		return nil, fmt.Errorf("failed to close fetch command: %w", err)
	}

	return &email, nil
}

// BuildReplyEmail returns the recipients, subject and threading headers of a
// reply to original. References follow RFC 5322 section 3.6.4: the parent's
// References (or its In-Reply-To), then the parent's Message-ID.
func BuildReplyEmail(original *Email, replyAll bool, senderEmail string) *Email {
	refs := append([]string{}, original.References...)
	if len(refs) == 0 && original.InReplyTo != "" {
		refs = append(refs, original.InReplyTo)
	}
	if original.MessageID != "" {
		refs = append(refs, original.MessageID)
	}

	reply := &Email{
		InReplyTo:  original.MessageID,
		References: refs,
	}
	if len(original.From) > 0 {
		reply.To = []Address{original.From[0]}
	}

	subject := original.Subject
	if !strings.HasPrefix(strings.ToLower(subject), "re:") {
		subject = "Re: " + subject
	}
	reply.Subject = subject

	if replyAll {
		for _, addr := range original.To {
			if !strings.EqualFold(addr.Address, senderEmail) {
				reply.To = append(reply.To, addr)
			}
		}
		for _, addr := range original.CC {
			if !strings.EqualFold(addr.Address, senderEmail) {
				reply.CC = append(reply.CC, addr)
			}
		}
	}

	return reply
}
