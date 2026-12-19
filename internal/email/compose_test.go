package email

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/emersion/go-message/mail"
)

const testSender = "me@icloud.com"

// writeTestFile creates a file in dir and returns its path.
func writeTestFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func topContentType(t *testing.T, raw []byte) string {
	t.Helper()
	r, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("cannot read message: %v", err)
	}
	defer r.Close()
	ct, _, err := r.Header.ContentType()
	if err != nil {
		t.Fatalf("cannot read Content-Type: %v", err)
	}
	return ct
}

func headerValue(t *testing.T, raw []byte, key string) string {
	t.Helper()
	r, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("cannot read message: %v", err)
	}
	defer r.Close()
	return r.Header.Get(key)
}

func pdfBytes() []byte {
	// Binary bytes, so that base64 round trips are checked.
	return append([]byte("%PDF-1.4\n"), 0x00, 0xff, 0x10, 0x80, '\n')
}

func TestBuildWithAttachments(t *testing.T) {
	dir := t.TempDir()
	pdf := writeTestFile(t, dir, "Contratto firmato è.pdf", pdfBytes())
	txt := writeTestFile(t, dir, "b c.txt", []byte("hello\n"))

	files, err := LoadAttachments([]string{pdf, txt})
	if err != nil {
		t.Fatal(err)
	}

	m := composition{From: testSender, To: []string{"bob@example.com"}, Subject: "Firma", Text: "Ciao, è firmato.", Attachments: files}
	raw, _, err := m.build()
	if err != nil {
		t.Fatal(err)
	}

	if got := topContentType(t, raw); got != "multipart/mixed" {
		t.Fatalf("Content-Type = %q, want multipart/mixed", got)
	}
	if !bytes.Contains(raw, []byte("filename*=utf-8''Contratto%20firmato%20%C3%A8.pdf")) {
		t.Errorf("non-ASCII filename is not RFC 2231 encoded:\n%s", raw)
	}

	t.Setenv("HOME", t.TempDir())
	text, _, attachments, err := ParseMIMEMessage(raw, "Drafts", 1)
	if err != nil {
		t.Fatal(err)
	}
	if text != "Ciao, è firmato." {
		t.Errorf("body = %q", text)
	}
	if len(attachments) != 2 {
		t.Fatalf("got %d attachments, want 2", len(attachments))
	}

	want := []struct {
		name, ct string
		data     []byte
	}{
		{"Contratto firmato è.pdf", "application/pdf", pdfBytes()},
		{"b c.txt", "text/plain", []byte("hello\n")},
	}
	for i, w := range want {
		a := attachments[i]
		if a.Filename != w.name || a.ContentType != w.ct || a.Size != int64(len(w.data)) {
			t.Errorf("attachment %d = %+v, want name=%q type=%q size=%d", i, a, w.name, w.ct, len(w.data))
		}
		saved, err := os.ReadFile(a.Path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(saved, w.data) {
			t.Errorf("attachment %d bytes differ", i)
		}
	}
}

func TestBuildWithoutAttachmentsKeepsStructure(t *testing.T) {
	cases := []struct {
		name       string
		text, html string
		want       string
	}{
		{"text only", "plain body", "", "text/plain"},
		{"html only", "", "<p>html</p>", "text/html"},
		{"text and html", "plain body", "<p>html</p>", "multipart/alternative"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := composition{From: testSender, To: []string{"bob@example.com"}, Subject: "s", Text: c.text, HTML: c.html}
			raw, _, err := m.build()
			if err != nil {
				t.Fatal(err)
			}
			if got := topContentType(t, raw); got != c.want {
				t.Fatalf("Content-Type = %q, want %q", got, c.want)
			}
		})
	}
}

func TestBuildDraftHeader(t *testing.T) {
	m := composition{From: testSender, To: []string{"bob@example.com"}, Subject: "s", Text: "x", Draft: true}
	raw, messageID, err := m.build()
	if err != nil {
		t.Fatal(err)
	}
	if got := headerValue(t, raw, draftTypeHeader); got != "com.apple.mail-draft" {
		t.Errorf("%s = %q", draftTypeHeader, got)
	}
	if !strings.HasSuffix(messageID, "@icloud.com") {
		t.Errorf("Message-ID = %q", messageID)
	}
	if got := headerValue(t, raw, "Message-Id"); got != "<"+messageID+">" {
		t.Errorf("Message-Id header = %q, want <%s>", got, messageID)
	}
}

func TestBuildRejectsInvalidAddress(t *testing.T) {
	m := composition{From: testSender, To: []string{"not an address"}, Text: "x"}
	if _, _, err := m.build(); err == nil {
		t.Fatal("expected an error for an invalid address")
	}
}

func TestReplyThreadingHeaders(t *testing.T) {
	original := &Email{
		MessageID:  "a@x",
		References: []string{"r1@x", "r2@x"},
		From:       []Address{{Name: "Bob", Address: "bob@x"}},
		To:         []Address{{Address: testSender}, {Address: "carol@x"}},
		Subject:    "Re: Contract",
	}

	reply := BuildReplyEmail(original, false, testSender)
	if reply.Subject != "Re: Contract" {
		t.Errorf("subject = %q, want one Re: prefix", reply.Subject)
	}
	if len(reply.To) != 1 || reply.To[0].Address != "bob@x" {
		t.Errorf("to = %+v", reply.To)
	}
	if !reflect.DeepEqual(original.References, []string{"r1@x", "r2@x"}) {
		t.Errorf("original References changed: %v", original.References)
	}

	m := composition{From: testSender, To: []string{"bob@x"}, Subject: reply.Subject, Text: "ok", InReplyTo: reply.InReplyTo, References: reply.References, Draft: true}
	raw, _, err := m.build()
	if err != nil {
		t.Fatal(err)
	}
	if got := headerValue(t, raw, "In-Reply-To"); got != "<a@x>" {
		t.Errorf("In-Reply-To = %q, want <a@x>", got)
	}
	if got := headerValue(t, raw, "References"); got != "<r1@x> <r2@x> <a@x>" {
		t.Errorf("References = %q, want <r1@x> <r2@x> <a@x>", got)
	}

	all := BuildReplyEmail(original, true, "ME@icloud.com")
	if len(all.To) != 2 || all.To[1].Address != "carol@x" {
		t.Errorf("reply-all to = %+v, want bob and carol only", all.To)
	}
}

func TestReplyReferencesFallBackToInReplyTo(t *testing.T) {
	original := &Email{MessageID: "b@x", InReplyTo: "a@x", From: []Address{{Address: "bob@x"}}, Subject: "Hi"}
	reply := BuildReplyEmail(original, false, testSender)
	if !reflect.DeepEqual(reply.References, []string{"a@x", "b@x"}) {
		t.Errorf("References = %v, want [a@x b@x]", reply.References)
	}
	if reply.Subject != "Re: Hi" {
		t.Errorf("subject = %q", reply.Subject)
	}
}

func TestHeaderReferences(t *testing.T) {
	raw := []byte("From: a@x\r\nReferences: <r1@x>\r\n <r2@x>\r\nSubject: s\r\n\r\nbody")
	if got := headerReferences(raw); !reflect.DeepEqual(got, []string{"r1@x", "r2@x"}) {
		t.Errorf("headerReferences = %v", got)
	}
	if got := headerReferences([]byte("From: a@x\r\n\r\nbody")); len(got) != 0 {
		t.Errorf("headerReferences without field = %v", got)
	}
}

func TestValidateAttachments(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.pdf")

	err := ValidateAttachments([]string{missing})
	if err == nil || !strings.Contains(err.Error(), "missing.pdf") {
		t.Fatalf("missing file: err = %v", err)
	}
	if err := ValidateAttachments([]string{dir}); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("directory: err = %v", err)
	}
	ok := writeTestFile(t, dir, "ok.txt", []byte("x"))
	if err := ValidateAttachments([]string{ok}); err != nil {
		t.Fatalf("valid file: err = %v", err)
	}
}

func TestContentTypeForFile(t *testing.T) {
	cases := map[string]string{
		"a.pdf":     "application/pdf",
		"a.PDF":     "application/pdf",
		"a.txt":     "text/plain",
		"a.unknown": "application/octet-stream",
		"noext":     "application/octet-stream",
	}
	for name, want := range cases {
		if got := contentTypeForFile(name); got != want {
			t.Errorf("contentTypeForFile(%q) = %q, want %q", name, got, want)
		}
	}
}

// storedDraft builds a reply draft with two attachments and an HTML body.
func storedDraft(t *testing.T) []byte {
	t.Helper()
	dir := t.TempDir()
	files, err := LoadAttachments([]string{
		writeTestFile(t, dir, "a.pdf", pdfBytes()),
		writeTestFile(t, dir, "b c è.txt", []byte("bee")),
	})
	if err != nil {
		t.Fatal(err)
	}
	m := composition{
		From: testSender, To: []string{"Bob <bob@x>"}, CC: []string{"carol@x"},
		Subject: "Re: Contract", Text: "old text", HTML: "<p>old</p>",
		InReplyTo: "a@x", References: []string{"r1@x", "a@x"},
		Attachments: files, Draft: true,
	}
	raw, _, err := m.build()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func fileNames(files []AttachmentData) []string {
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.Filename
	}
	return names
}

func TestApplyDraftUpdate(t *testing.T) {
	raw := storedDraft(t)
	extra := writeTestFile(t, t.TempDir(), "x.txt", []byte("extra"))

	t.Run("subject only keeps everything else", func(t *testing.T) {
		msg, _, err := applyDraftUpdate(raw, DraftUpdate{Subject: "Re: Contract v2"}, testSender)
		if err != nil {
			t.Fatal(err)
		}
		m, err := compositionFromRaw(msg)
		if err != nil {
			t.Fatal(err)
		}
		if m.Subject != "Re: Contract v2" || m.Text != "old text" || m.HTML != "<p>old</p>" {
			t.Errorf("got subject=%q text=%q html=%q", m.Subject, m.Text, m.HTML)
		}
		if m.InReplyTo != "a@x" || !reflect.DeepEqual(m.References, []string{"r1@x", "a@x"}) {
			t.Errorf("threading lost: in-reply-to=%q references=%v", m.InReplyTo, m.References)
		}
		if !reflect.DeepEqual(m.To, []string{`"Bob" <bob@x>`}) || !reflect.DeepEqual(m.CC, []string{"<carol@x>"}) {
			t.Errorf("recipients = %v / %v", m.To, m.CC)
		}
		if got := fileNames(m.Attachments); !reflect.DeepEqual(got, []string{"a.pdf", "b c è.txt"}) {
			t.Errorf("attachments = %v", got)
		}
		if !bytes.Equal(m.Attachments[0].Data, pdfBytes()) {
			t.Error("attachment bytes changed")
		}
		if got := headerValue(t, msg, draftTypeHeader); got == "" {
			t.Error("updated draft lost the draft header")
		}
	})

	t.Run("attach adds a file", func(t *testing.T) {
		msg, _, err := applyDraftUpdate(raw, DraftUpdate{Attachments: []string{extra}}, testSender)
		if err != nil {
			t.Fatal(err)
		}
		m, _ := compositionFromRaw(msg)
		if got := fileNames(m.Attachments); !reflect.DeepEqual(got, []string{"a.pdf", "b c è.txt", "x.txt"}) {
			t.Errorf("attachments = %v", got)
		}
	})

	t.Run("clear then attach replaces the files", func(t *testing.T) {
		msg, _, err := applyDraftUpdate(raw, DraftUpdate{ClearAttachments: true, Attachments: []string{extra}}, testSender)
		if err != nil {
			t.Fatal(err)
		}
		m, _ := compositionFromRaw(msg)
		if got := fileNames(m.Attachments); !reflect.DeepEqual(got, []string{"x.txt"}) {
			t.Errorf("attachments = %v", got)
		}
	})

	t.Run("clear alone removes the files", func(t *testing.T) {
		msg, _, err := applyDraftUpdate(raw, DraftUpdate{ClearAttachments: true}, testSender)
		if err != nil {
			t.Fatal(err)
		}
		if got := topContentType(t, msg); got != "multipart/alternative" {
			t.Errorf("Content-Type = %q, want multipart/alternative", got)
		}
	})

	t.Run("new body replaces text and html", func(t *testing.T) {
		msg, _, err := applyDraftUpdate(raw, DraftUpdate{Body: "new text"}, testSender)
		if err != nil {
			t.Fatal(err)
		}
		m, _ := compositionFromRaw(msg)
		if m.Text != "new text" || m.HTML != "" {
			t.Errorf("text=%q html=%q", m.Text, m.HTML)
		}
		if len(m.Attachments) != 2 {
			t.Errorf("attachments = %d, want 2", len(m.Attachments))
		}
	})

	t.Run("missing attachment fails", func(t *testing.T) {
		if _, _, err := applyDraftUpdate(raw, DraftUpdate{Attachments: []string{"/no/such/file.pdf"}}, testSender); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestPrepareDraftForSend(t *testing.T) {
	t.Run("keeps body, attachments and threading", func(t *testing.T) {
		raw := storedDraft(t)
		msg, rcpts, err := prepareDraftForSend(raw)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(rcpts, []string{"bob@x", "carol@x"}) {
			t.Errorf("rcpts = %v", rcpts)
		}
		if got := headerValue(t, msg, draftTypeHeader); got != "" {
			t.Errorf("draft header still present: %q", got)
		}
		if got := headerValue(t, msg, "In-Reply-To"); got != "<a@x>" {
			t.Errorf("In-Reply-To = %q", got)
		}
		rawBody := raw[bytes.Index(raw, []byte("\r\n\r\n")):]
		if !bytes.HasSuffix(msg, rawBody) {
			t.Error("body bytes changed")
		}
		m, err := compositionFromRaw(msg)
		if err != nil {
			t.Fatal(err)
		}
		if got := fileNames(m.Attachments); !reflect.DeepEqual(got, []string{"a.pdf", "b c è.txt"}) {
			t.Errorf("attachments = %v", got)
		}
	})

	t.Run("bcc is a recipient but not a header", func(t *testing.T) {
		raw := []byte("From: me@icloud.com\r\nTo: bob@x\r\nBcc: secret@x\r\n" +
			"X-Uniform-Type-Identifier: com.apple.mail-draft\r\nSubject: s\r\n\r\nbody\r\n")
		msg, rcpts, err := prepareDraftForSend(raw)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(rcpts, []string{"bob@x", "secret@x"}) {
			t.Errorf("rcpts = %v", rcpts)
		}
		if bytes.Contains(msg, []byte("secret@x")) || bytes.Contains(msg, []byte("Uniform-Type")) {
			t.Errorf("message still has Bcc or draft header:\n%s", msg)
		}
		if !bytes.HasSuffix(msg, []byte("\r\n\r\nbody\r\n")) {
			t.Errorf("body changed:\n%s", msg)
		}
	})

	t.Run("no recipients fails", func(t *testing.T) {
		if _, _, err := prepareDraftForSend([]byte("From: me@icloud.com\r\nSubject: s\r\n\r\nbody")); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestResolveBody(t *testing.T) {
	dir := t.TempDir()
	html := writeTestFile(t, dir, "b.HTML", []byte("<p>x</p>"))
	txt := writeTestFile(t, dir, "b.txt", []byte("plain"))

	if text, h, _ := resolveBody("inline", ""); text != "inline" || h != "" {
		t.Errorf("inline body: %q %q", text, h)
	}
	if text, h, _ := resolveBody("ignored", html); text != "" || h != "<p>x</p>" {
		t.Errorf("html file: %q %q", text, h)
	}
	if text, h, _ := resolveBody("", txt); text != "plain" || h != "" {
		t.Errorf("text file: %q %q", text, h)
	}
	if _, _, err := resolveBody("", filepath.Join(dir, "missing.txt")); err == nil {
		t.Error("missing body file: expected an error")
	}
}
