package email

import (
	"errors"
	"fmt"
)

type SendOptions struct {
	To       []string
	CC       []string
	BCC      []string
	Subject  string
	Body     string
	HTMLBody string
	// BodyFile replaces Body. A file with the .html extension gives an HTML body.
	BodyFile string
	// Attachments are file paths. Each file becomes one attachment part.
	Attachments []string

	// InReplyTo and References hold message IDs without angle brackets.
	InReplyTo  string
	References []string
}

// SendEmail builds the message, sends it over SMTP and saves a copy in
// SentMailbox. The message is built before any connection is opened, so a
// bad attachment path or address sends nothing.
func (c *Client) SendEmail(opts SendOptions) error {
	msg, err := c.buildMessage(opts)
	if err != nil {
		return fmt.Errorf("failed to build message: %w", err)
	}

	rcpts, err := parseAddresses(append(append(append([]string{}, opts.To...), opts.CC...), opts.BCC...))
	if err != nil {
		return err
	}
	if len(rcpts) == 0 {
		return errors.New("no recipients")
	}
	addrs := make([]string, len(rcpts))
	for i, r := range rcpts {
		addrs[i] = r.Address
	}

	return c.sendRaw(msg, addrs)
}

func (c *Client) buildMessage(opts SendOptions) ([]byte, error) {
	text, html, err := resolveBody(opts.Body, opts.BodyFile)
	if err != nil {
		return nil, err
	}
	if opts.BodyFile == "" && opts.HTMLBody != "" {
		html = opts.HTMLBody
	}
	attachments, err := LoadAttachments(opts.Attachments)
	if err != nil {
		return nil, err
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
	}
	msg, _, err := m.build()
	return msg, err
}

// sendRaw sends msg to rcpts over SMTP and saves a copy in SentMailbox.
// A failed copy returns ErrSaveSent: the message itself was sent.
func (c *Client) sendRaw(msg []byte, rcpts []string) error {
	smtpClient, err := c.ConnectSMTP()
	if err != nil {
		return err
	}
	defer smtpClient.Close()

	if err := smtpClient.Mail(c.email, nil); err != nil {
		return fmt.Errorf("failed to set sender: %w", err)
	}

	for _, rcpt := range rcpts {
		if err := smtpClient.Rcpt(rcpt, nil); err != nil {
			return fmt.Errorf("failed to add recipient %s: %w", rcpt, err)
		}
	}

	wc, err := smtpClient.Data()
	if err != nil {
		return fmt.Errorf("failed to get data writer: %w", err)
	}

	if _, err := wc.Write(msg); err != nil {
		wc.Close()
		return fmt.Errorf("failed to write message: %w", err)
	}

	if err := wc.Close(); err != nil {
		return fmt.Errorf("failed to close data writer: %w", err)
	}

	if err := c.saveToSent(msg); err != nil {
		return fmt.Errorf("%w: %v", ErrSaveSent, err)
	}

	return nil
}
