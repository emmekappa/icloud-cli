package email

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

func listData(entries ...any) []*imap.ListData {
	var list []*imap.ListData
	for _, e := range entries {
		switch v := e.(type) {
		case string:
			list = append(list, &imap.ListData{Mailbox: v})
		case *imap.ListData:
			list = append(list, v)
		}
	}
	return list
}

func TestPickTrashMailbox(t *testing.T) {
	tests := []struct {
		name string
		list []*imap.ListData
		want string
	}{
		{
			name: "iCloud: attribute on Deleted Messages",
			list: listData("INBOX", "Deleted Items",
				&imap.ListData{Mailbox: "Deleted Messages", Attrs: []imap.MailboxAttr{imap.MailboxAttrTrash}},
				&imap.ListData{Mailbox: "Sent Messages", Attrs: []imap.MailboxAttr{imap.MailboxAttrSent}}),
			want: "Deleted Messages",
		},
		{
			name: "attribute wins over a name match",
			list: listData("Trash", &imap.ListData{Mailbox: "Bin", Attrs: []imap.MailboxAttr{"\\trash"}}),
			want: "Bin",
		},
		{
			name: "attribute on a Noselect mailbox is skipped",
			list: listData("Deleted Messages",
				&imap.ListData{Mailbox: "Bin", Attrs: []imap.MailboxAttr{imap.MailboxAttrTrash, imap.MailboxAttrNoSelect}}),
			want: "Deleted Messages",
		},
		{
			name: "Deleted Messages comes before Trash",
			list: listData("Trash", "Deleted Messages"),
			want: "Deleted Messages",
		},
		{
			name: "name match is not case-sensitive",
			list: listData("INBOX", "trash"),
			want: "trash",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := pickTrashMailbox(tt.list)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}

	t.Run("no trash mailbox", func(t *testing.T) {
		// "Deleted Items" is a normal folder on iCloud, not the trash.
		_, err := pickTrashMailbox(listData("INBOX", "Deleted Items", "Archive"))
		if !errors.Is(err, ErrNoTrashMailbox) {
			t.Fatalf("err = %v, want ErrNoTrashMailbox", err)
		}
		for _, name := range trashNames {
			if !strings.Contains(err.Error(), strconv.Quote(name)) {
				t.Errorf("error does not name %q: %v", name, err)
			}
		}
	})
}

func TestTrashListOptions(t *testing.T) {
	tests := []struct {
		name string
		caps imap.CapSet
		want *imap.ListOptions
	}{
		{"iCloud: plain LIST", iCloudCaps, nil},
		{"SPECIAL-USE without LIST-EXTENDED", imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapSpecialUse: {}}, nil},
		{"LIST-EXTENDED without SPECIAL-USE", imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapListExtended: {}}, nil},
		{"SPECIAL-USE and LIST-EXTENDED", specialUseCaps, &imap.ListOptions{ReturnSpecialUse: true}},
		{"IMAP4rev2 and SPECIAL-USE", imap.CapSet{imap.CapIMAP4rev2: {}, imap.CapSpecialUse: {}}, &imap.ListOptions{ReturnSpecialUse: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := trashListOptions(tt.caps); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

// specialUseCaps are the capabilities of a server that accepts
// LIST RETURN (SPECIAL-USE).
var specialUseCaps = imap.CapSet{
	imap.CapIMAP4rev1:    {},
	imap.CapUIDPlus:      {},
	imap.CapSpecialUse:   {},
	imap.CapListExtended: {},
}

// capCases are the capability sets to test moves with: iCloud (fallback with
// UID COPY, STORE and UID EXPUNGE) and a server with native MOVE.
var capCases = []struct {
	name string
	caps imap.CapSet
}{
	{"iCloud caps (no MOVE, UIDPLUS)", iCloudCaps},
	{"IMAP4rev2 (MOVE)", imap.CapSet{imap.CapIMAP4rev2: {}}},
}

func selectMailbox(t *testing.T, c *imapclient.Client, mailbox string) {
	t.Helper()
	if _, err := c.Select(mailbox, nil).Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestMoveUIDKeepsOtherDeletedMessages(t *testing.T) {
	for _, cc := range capCases {
		t.Run(cc.name, func(t *testing.T) {
			dial := startIMAPServer(t, cc.caps, "Archive")
			c := dial()
			flagged := appendTestMessage(t, c, "INBOX", "flagged by another client")
			moved := appendTestMessage(t, c, "INBOX", "move me")

			// Another client (for example Mail.app) flags a message
			// \Deleted and does not expunge it.
			other := dial()
			selectMailbox(t, other, "INBOX")
			if err := other.Store(imap.UIDSetNum(imap.UID(flagged)), &imap.StoreFlags{
				Op:    imap.StoreFlagsAdd,
				Flags: []imap.Flag{imap.FlagDeleted},
			}, nil).Close(); err != nil {
				t.Fatal(err)
			}

			selectMailbox(t, c, "INBOX")
			if err := moveUID(c, moved, "Archive"); err != nil {
				t.Fatal(err)
			}

			check := dial()
			if got := mailboxUIDs(t, check, "INBOX"); !reflect.DeepEqual(got, []uint32{flagged}) {
				t.Errorf("INBOX UIDs = %v, want only the flagged message %d", got, flagged)
			}
			if got := mailboxUIDs(t, check, "Archive"); len(got) != 1 {
				t.Errorf("Archive has %d messages, want 1", len(got))
			}
		})
	}
}

func TestMoveUIDToMissingMailboxKeepsMessage(t *testing.T) {
	for _, cc := range capCases {
		t.Run(cc.name, func(t *testing.T) {
			dial := startIMAPServer(t, cc.caps)
			c := dial()
			uid := appendTestMessage(t, c, "INBOX", "keep me")

			selectMailbox(t, c, "INBOX")
			if err := moveUID(c, uid, "Missing"); err == nil {
				t.Fatal("expected an error for a missing mailbox")
			}

			if got := mailboxUIDs(t, dial(), "INBOX"); !reflect.DeepEqual(got, []uint32{uid}) {
				t.Errorf("INBOX UIDs = %v, want %d: a failed move must not delete the message", got, uid)
			}
		})
	}
}

func TestMoveToTrash(t *testing.T) {
	t.Run("server with SPECIAL-USE", func(t *testing.T) {
		// The server accepts LIST RETURN (SPECIAL-USE). The in-memory server
		// cannot set \Trash, so the name match finds the trash.
		dial := startIMAPServer(t, specialUseCaps, "Deleted Messages")
		c := dial()
		uid := appendTestMessage(t, c, "INBOX", "delete me")
		trash, err := moveToTrash(c, "INBOX", uid)
		if err != nil {
			t.Fatal(err)
		}
		if trash != "Deleted Messages" {
			t.Errorf("trash = %q, want %q", trash, "Deleted Messages")
		}
		if got := mailboxUIDs(t, dial(), "Deleted Messages"); len(got) != 1 {
			t.Errorf("Deleted Messages UIDs = %v, want 1 message", got)
		}
	})

	dial := startIMAPServer(t, iCloudCaps, "Deleted Items", "Deleted Messages")
	c := dial()
	uid := appendTestMessage(t, c, "INBOX", "delete me")

	trash, err := moveToTrash(c, "INBOX", uid)
	if err != nil {
		t.Fatal(err)
	}
	if trash != "Deleted Messages" {
		t.Errorf("trash = %q, want %q", trash, "Deleted Messages")
	}

	check := dial()
	if got := mailboxUIDs(t, check, "INBOX"); len(got) != 0 {
		t.Errorf("INBOX still has %v", got)
	}
	trashUIDs := mailboxUIDs(t, check, "Deleted Messages")
	if len(trashUIDs) != 1 {
		t.Fatalf("Deleted Messages has %d messages, want 1", len(trashUIDs))
	}
	if got := mailboxUIDs(t, check, "Deleted Items"); len(got) != 0 {
		t.Errorf("Deleted Items has %v, want nothing", got)
	}

	t.Run("message already in the trash", func(t *testing.T) {
		_, err := moveToTrash(dial(), "Deleted Messages", trashUIDs[0])
		if err == nil || !strings.Contains(err.Error(), "already") {
			t.Fatalf("err = %v, want an 'already in the trash' error", err)
		}
		if got := mailboxUIDs(t, dial(), "Deleted Messages"); !reflect.DeepEqual(got, trashUIDs) {
			t.Errorf("Deleted Messages UIDs = %v, want %v", got, trashUIDs)
		}
	})

	t.Run("no trash mailbox", func(t *testing.T) {
		dial := startIMAPServer(t, iCloudCaps)
		c := dial()
		uid := appendTestMessage(t, c, "INBOX", "nowhere to go")
		if _, err := moveToTrash(c, "INBOX", uid); !errors.Is(err, ErrNoTrashMailbox) {
			t.Fatalf("err = %v, want ErrNoTrashMailbox", err)
		}
		if got := mailboxUIDs(t, dial(), "INBOX"); len(got) != 1 {
			t.Errorf("INBOX UIDs = %v, want the message to stay", got)
		}
	})
}
