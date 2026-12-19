package email

import (
	"fmt"
	"io"
	"log"
	"net"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
)

// iCloudCaps are the capabilities of imap.mail.me.com that matter here: no
// MOVE, but UIDPLUS.
var iCloudCaps = imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}}

// startIMAPServer starts an in-memory IMAP server with the given capabilities
// and the given mailboxes. It returns a function that opens a logged-in
// client.
func startIMAPServer(t *testing.T, caps imap.CapSet, mailboxes ...string) func() *imapclient.Client {
	t.Helper()

	user := imapmemserver.NewUser("user", "pass")
	for _, name := range append([]string{"INBOX"}, mailboxes...) {
		if err := user.Create(name, nil); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}
	mem := imapmemserver.New()
	mem.AddUser(user)

	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:         caps,
		InsecureAuth: true,
		Logger:       log.New(io.Discard, "", 0),
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })

	return func() *imapclient.Client {
		t.Helper()
		c, err := imapclient.DialInsecure(ln.Addr().String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		if err := c.Login("user", "pass").Wait(); err != nil {
			t.Fatal(err)
		}
		return c
	}
}

// appendTestMessage appends a small message and returns its UID.
func appendTestMessage(t *testing.T, c *imapclient.Client, mailbox, subject string) uint32 {
	t.Helper()
	msg := []byte(fmt.Sprintf("From: a@example.com\r\nTo: b@example.com\r\nSubject: %s\r\n\r\nbody\r\n", subject))
	cmd := c.Append(mailbox, int64(len(msg)), nil)
	if _, err := cmd.Write(msg); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := cmd.Wait()
	if err != nil {
		t.Fatal(err)
	}
	return uint32(data.UID)
}

// mailboxUIDs returns the UIDs of all messages in a mailbox.
func mailboxUIDs(t *testing.T, c *imapclient.Client, mailbox string) []uint32 {
	t.Helper()
	if _, err := c.Select(mailbox, &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		t.Fatal(err)
	}
	data, err := c.UIDSearch(&imap.SearchCriteria{}, nil).Wait()
	if err != nil {
		t.Fatal(err)
	}
	var uids []uint32
	for _, uid := range data.AllUIDs() {
		uids = append(uids, uint32(uid))
	}
	return uids
}
