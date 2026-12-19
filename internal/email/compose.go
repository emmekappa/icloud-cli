package email

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"
	"github.com/google/uuid"
)

// draftTypeHeader marks a message as a Mail.app draft.
const draftTypeHeader = "X-Uniform-Type-Identifier"

// draftOnlyHeaders are removed from a draft before it is sent.
var draftOnlyHeaders = []string{
	draftTypeHeader,
	"X-Apple-Auto-Saved",
	"X-Apple-Mail-Plain-Text-Draft",
}

// AttachmentData is a file attached to an outgoing message.
type AttachmentData struct {
	Filename    string
	ContentType string
	Data        []byte
}

// composition is the content of an outgoing message or draft.
// Message identifiers are stored without angle brackets.
type composition struct {
	From        string
	To          []string
	CC          []string
	Subject     string
	Text        string
	HTML        string
	InReplyTo   string
	References  []string
	Attachments []AttachmentData
	Draft       bool
}

// ValidateAttachments makes sure that every path is a readable regular file.
// Call it before any network operation, so that a bad path stops the command
// before anything is sent or saved.
func ValidateAttachments(paths []string) error {
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			return fmt.Errorf("cannot attach %q: %w", p, err)
		}
		if info.IsDir() {
			return fmt.Errorf("cannot attach %q: it is a directory", p)
		}
		f, err := os.Open(p)
		if err != nil {
			return fmt.Errorf("cannot attach %q: %w", p, err)
		}
		f.Close()
	}
	return nil
}

// LoadAttachments reads the files to attach. The content type comes from the
// file extension, with application/octet-stream as the fallback.
func LoadAttachments(paths []string) ([]AttachmentData, error) {
	if err := ValidateAttachments(paths); err != nil {
		return nil, err
	}
	result := make([]AttachmentData, 0, len(paths))
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("cannot attach %q: %w", p, err)
		}
		result = append(result, AttachmentData{
			Filename:    filepath.Base(p),
			ContentType: contentTypeForFile(p),
			Data:        data,
		})
	}
	return result, nil
}

func contentTypeForFile(path string) string {
	ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if ct == "" {
		return "application/octet-stream"
	}
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || mediaType == "" {
		return "application/octet-stream"
	}
	return mediaType
}

// resolveBody returns the text and HTML bodies. A body file replaces the body
// text; a file with the .html extension gives an HTML body.
func resolveBody(body, bodyFile string) (text, html string, err error) {
	if bodyFile == "" {
		return body, "", nil
	}
	content, err := os.ReadFile(bodyFile)
	if err != nil {
		return "", "", fmt.Errorf("failed to read body file: %w", err)
	}
	if strings.HasSuffix(strings.ToLower(bodyFile), ".html") {
		return "", string(content), nil
	}
	return string(content), "", nil
}

// parseAddresses parses each entry as an RFC 5322 address ("a@b.c" or
// "Name <a@b.c>").
func parseAddresses(list []string) ([]*mail.Address, error) {
	result := make([]*mail.Address, 0, len(list))
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		addr, err := mail.ParseAddress(s)
		if err != nil {
			return nil, fmt.Errorf("invalid address %q: %w", s, err)
		}
		result = append(result, addr)
	}
	return result, nil
}

func messageIDDomain(from string) string {
	if idx := strings.LastIndex(from, "@"); idx >= 0 && idx < len(from)-1 {
		return from[idx+1:]
	}
	return "localhost"
}

// build writes the composition as an RFC 5322 message. It returns the raw
// message and its Message-ID (without angle brackets).
func (m *composition) build() ([]byte, string, error) {
	var h mail.Header
	h.SetDate(time.Now())
	messageID := fmt.Sprintf("%s@%s", uuid.New().String(), messageIDDomain(m.From))
	h.SetMessageID(messageID)

	from, err := parseAddresses([]string{m.From})
	if err != nil {
		return nil, "", err
	}
	h.SetAddressList("From", from)

	to, err := parseAddresses(m.To)
	if err != nil {
		return nil, "", err
	}
	if len(to) > 0 {
		h.SetAddressList("To", to)
	}
	cc, err := parseAddresses(m.CC)
	if err != nil {
		return nil, "", err
	}
	if len(cc) > 0 {
		h.SetAddressList("Cc", cc)
	}
	if m.Subject != "" {
		h.SetSubject(m.Subject)
	}
	if m.InReplyTo != "" {
		h.SetMsgIDList("In-Reply-To", []string{m.InReplyTo})
	}
	if len(m.References) > 0 {
		h.SetMsgIDList("References", m.References)
	}
	if m.Draft {
		h.Set(draftTypeHeader, "com.apple.mail-draft")
	}

	var buf bytes.Buffer
	if len(m.Attachments) == 0 {
		err = writeBodyOnly(&buf, h, m.Text, m.HTML)
	} else {
		err = writeMixed(&buf, h, m.Text, m.HTML, m.Attachments)
	}
	if err != nil {
		return nil, "", fmt.Errorf("failed to build message: %w", err)
	}
	return buf.Bytes(), messageID, nil
}

func textHeader(mediaType string) mail.InlineHeader {
	var h mail.InlineHeader
	h.SetContentType(mediaType, map[string]string{"charset": "utf-8"})
	h.Set("Content-Transfer-Encoding", "quoted-printable")
	return h
}

func writePart(w io.WriteCloser, data []byte) error {
	if _, err := w.Write(data); err != nil {
		w.Close()
		return err
	}
	return w.Close()
}

// writeBodyOnly writes a message without attachments: text/plain, text/html,
// or multipart/alternative when both bodies are present.
func writeBodyOnly(buf *bytes.Buffer, h mail.Header, text, html string) error {
	if text != "" && html != "" {
		iw, err := mail.CreateInlineWriter(buf, h)
		if err != nil {
			return err
		}
		if err := writeAlternatives(iw, text, html); err != nil {
			return err
		}
		return iw.Close()
	}

	mediaType, body := "text/plain", text
	if html != "" {
		mediaType, body = "text/html", html
	}
	h.SetContentType(mediaType, map[string]string{"charset": "utf-8"})
	h.Set("Content-Transfer-Encoding", "quoted-printable")
	w, err := mail.CreateSingleInlineWriter(buf, h)
	if err != nil {
		return err
	}
	return writePart(w, []byte(body))
}

func writeAlternatives(iw *mail.InlineWriter, text, html string) error {
	tw, err := iw.CreatePart(textHeader("text/plain"))
	if err != nil {
		return err
	}
	if err := writePart(tw, []byte(text)); err != nil {
		return err
	}
	hw, err := iw.CreatePart(textHeader("text/html"))
	if err != nil {
		return err
	}
	return writePart(hw, []byte(html))
}

// writeMixed writes a multipart/mixed message: the body first, then one part
// for each attachment.
func writeMixed(buf *bytes.Buffer, h mail.Header, text, html string, attachments []AttachmentData) error {
	mw, err := mail.CreateWriter(buf, h)
	if err != nil {
		return err
	}

	if text != "" && html != "" {
		iw, err := mw.CreateInline()
		if err != nil {
			return err
		}
		if err := writeAlternatives(iw, text, html); err != nil {
			return err
		}
		if err := iw.Close(); err != nil {
			return err
		}
	} else {
		mediaType, body := "text/plain", text
		if html != "" {
			mediaType, body = "text/html", html
		}
		w, err := mw.CreateSingleInline(textHeader(mediaType))
		if err != nil {
			return err
		}
		if err := writePart(w, []byte(body)); err != nil {
			return err
		}
	}

	for _, att := range attachments {
		var ah mail.AttachmentHeader
		ct := att.ContentType
		if ct == "" {
			ct = "application/octet-stream"
		}
		// Same scheme as Mail.app: the standard Content-Disposition
		// "filename" uses RFC 2231 (mime.FormatMediaType gives
		// filename*=utf-8''... for non-ASCII names), and the Content-Type
		// "name" uses RFC 2047 for older clients.
		ah.SetContentType(ct, map[string]string{"name": att.Filename})
		ah.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": att.Filename}))
		w, err := mw.CreateAttachment(ah)
		if err != nil {
			return err
		}
		if err := writePart(w, att.Data); err != nil {
			return err
		}
	}

	return mw.Close()
}

// parsedMessage is the content of a raw message, read in memory.
type parsedMessage struct {
	Header mail.Header
	Text   string
	HTML   string
	Files  []AttachmentData
}

// readMIME reads the first text body, the first HTML body and every file
// part (attachments and inline media) of a raw message.
func readMIME(raw []byte) (*parsedMessage, error) {
	r, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer r.Close()

	p := &parsedMessage{Header: r.Header}
	for {
		part, err := r.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			// A malformed part stops the walk; keep what was read so far.
			break
		}

		switch h := part.Header.(type) {
		case *mail.InlineHeader:
			contentType, params, _ := h.ContentType()
			body, err := io.ReadAll(part.Body)
			if err != nil {
				continue
			}
			switch {
			case strings.HasPrefix(contentType, "text/plain"):
				if p.Text == "" {
					p.Text = string(body)
				}
			case strings.HasPrefix(contentType, "text/html"):
				if p.HTML == "" {
					p.HTML = string(body)
				}
			case isMediaType(contentType):
				filename := getFilenameFromParams(params, h)
				if filename == "" {
					filename = fmt.Sprintf("inline_%d%s", len(p.Files)+1, getExtensionForContentType(contentType))
				}
				p.Files = append(p.Files, AttachmentData{Filename: filename, ContentType: contentType, Data: body})
			}

		case *mail.AttachmentHeader:
			filename, err := h.Filename()
			if err != nil || filename == "" {
				filename = fmt.Sprintf("attachment_%d", len(p.Files)+1)
			}
			filename = decodeFilename(filename)
			contentType, _, _ := h.ContentType()
			body, err := io.ReadAll(part.Body)
			if err != nil {
				continue
			}
			p.Files = append(p.Files, AttachmentData{Filename: filename, ContentType: contentType, Data: body})
		}
	}
	return p, nil
}

// headerReferences returns the References field of a raw message, without
// angle brackets.
func headerReferences(raw []byte) []string {
	h, err := textproto.ReadHeader(bufio.NewReader(bytes.NewReader(raw)))
	if err != nil {
		return nil
	}
	mh := mail.Header{Header: messageHeader(h)}
	refs, err := mh.MsgIDList("References")
	if err != nil {
		return nil
	}
	return refs
}

func messageHeader(h textproto.Header) message.Header {
	return message.Header{Header: h}
}

func addressStrings(addrs []*mail.Address) []string {
	result := make([]string, 0, len(addrs))
	for _, a := range addrs {
		result = append(result, a.String())
	}
	return result
}

// compositionFromRaw reads a stored message (usually a draft) back into a
// composition.
func compositionFromRaw(raw []byte) (*composition, error) {
	p, err := readMIME(raw)
	if err != nil {
		return nil, fmt.Errorf("failed to read stored message: %w", err)
	}
	to, _ := p.Header.AddressList("To")
	cc, _ := p.Header.AddressList("Cc")
	subject, _ := p.Header.Subject()
	inReplyTo, _ := p.Header.MsgIDList("In-Reply-To")
	refs, _ := p.Header.MsgIDList("References")

	m := &composition{
		To:          addressStrings(to),
		CC:          addressStrings(cc),
		Subject:     subject,
		Text:        p.Text,
		HTML:        p.HTML,
		References:  refs,
		Attachments: p.Files,
	}
	if len(inReplyTo) > 0 {
		m.InReplyTo = inReplyTo[0]
	}
	return m, nil
}

// DraftUpdate lists the changes for an existing draft. Empty fields keep the
// stored value.
type DraftUpdate struct {
	To      []string
	CC      []string
	Subject string
	// Body or BodyFile replace the whole stored body (text and HTML).
	Body     string
	BodyFile string
	// ClearAttachments removes the stored attachments before Attachments
	// (file paths) are added.
	ClearAttachments bool
	Attachments      []string
}

// applyDraftUpdate applies upd to the stored draft raw and returns the new
// draft message and its Message-ID. Threading headers and attachments are
// kept unless upd changes them.
func applyDraftUpdate(raw []byte, upd DraftUpdate, from string) ([]byte, string, error) {
	newFiles, err := LoadAttachments(upd.Attachments)
	if err != nil {
		return nil, "", err
	}
	m, err := compositionFromRaw(raw)
	if err != nil {
		return nil, "", err
	}
	m.From = from
	m.Draft = true

	if len(upd.To) > 0 {
		m.To = upd.To
	}
	if len(upd.CC) > 0 {
		m.CC = upd.CC
	}
	if upd.Subject != "" {
		m.Subject = upd.Subject
	}
	if upd.Body != "" || upd.BodyFile != "" {
		text, html, err := resolveBody(upd.Body, upd.BodyFile)
		if err != nil {
			return nil, "", err
		}
		m.Text, m.HTML = text, html
	}
	if upd.ClearAttachments {
		m.Attachments = nil
	}
	m.Attachments = append(m.Attachments, newFiles...)

	return m.build()
}

// prepareDraftForSend turns a stored draft into the message to send. It
// removes the draft-only headers and the Bcc field, sets a new Date, and
// keeps the body bytes unchanged. It returns the message and the SMTP
// recipients (To, Cc and Bcc).
func prepareDraftForSend(raw []byte) ([]byte, []string, error) {
	br := bufio.NewReader(bytes.NewReader(raw))
	th, err := textproto.ReadHeader(br)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read draft header: %w", err)
	}
	body, err := io.ReadAll(br)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read draft body: %w", err)
	}

	h := mail.Header{Header: messageHeader(th)}
	var rcpts []string
	for _, key := range []string{"To", "Cc", "Bcc"} {
		addrs, err := h.AddressList(key)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid %s field in draft: %w", key, err)
		}
		for _, a := range addrs {
			rcpts = append(rcpts, a.Address)
		}
	}
	if len(rcpts) == 0 {
		return nil, nil, errors.New("draft has no recipients")
	}

	for _, key := range draftOnlyHeaders {
		h.Del(key)
	}
	h.Del("Bcc")
	h.SetDate(time.Now())

	var buf bytes.Buffer
	if err := textproto.WriteHeader(&buf, h.Header.Header); err != nil {
		return nil, nil, fmt.Errorf("failed to write draft header: %w", err)
	}
	buf.Write(body)
	return buf.Bytes(), rcpts, nil
}
