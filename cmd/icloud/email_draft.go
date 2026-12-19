package icloud

import (
	"errors"
	"fmt"
	"os"

	"github.com/jingkaihe/icloud-cli/internal/email"
	"github.com/spf13/cobra"
)

var emailDraftCmd = &cobra.Command{
	Use:   "draft",
	Short: "Manage email drafts",
	Long:  `Create, list, update, delete, and send email drafts.`,
}

var emailDraftCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Create a new draft",
	Long: `Create a new email draft.

To save a reply draft inside the original thread, use
"icloud email reply <uid> -m MAILBOX --draft".

Examples:
  icloud email draft create -t "john@example.com" -s "Hello" -B "Draft message"
  icloud email draft create -t "john@example.com" -s "Report" -f ./report.txt
  icloud email draft create -t "john@example.com" -s "Contract" -B "See attached" --attach ./contract.pdf`,
	RunE: runDraftCreate,
}

var emailDraftListCmd = &cobra.Command{
	Use:   "list",
	Short: "List drafts",
	Long: `List all email drafts.

Examples:
  icloud email draft list
  icloud email draft list -n 50 -o json`,
	RunE: runDraftList,
}

var emailDraftGetCmd = &cobra.Command{
	Use:   "get <uid>",
	Short: "Get a specific draft by UID",
	Long: `Read a specific draft by its UID.

Examples:
  icloud email draft get 12345
  icloud email draft get 12345 -o json`,
	Args: cobra.ExactArgs(1),
	RunE: runDraftGet,
}

var emailDraftUpdateCmd = &cobra.Command{
	Use:   "update <uid>",
	Short: "Update a draft",
	Long: `Update an existing draft by its UID.

The draft is saved again with a new UID. Fields without a flag keep their
values, including the attachments and the threading headers of a reply draft.
A new body (-B or -f) replaces the whole old body, text and HTML.

Attachments: --attach adds files to the existing ones. --clear-attachments
removes the existing ones first.

Examples:
  icloud email draft update 12345 -s "New Subject"
  icloud email draft update 12345 -B "Updated body"
  icloud email draft update 12345 --attach ./extra.pdf
  icloud email draft update 12345 --clear-attachments --attach ./final.pdf`,
	Args: cobra.ExactArgs(1),
	RunE: runDraftUpdate,
}

var emailDraftDeleteCmd = &cobra.Command{
	Use:   "delete <uid>",
	Short: "Delete a draft",
	Long: `Delete a draft by its UID.

Examples:
  icloud email draft delete 12345
  icloud email draft delete 12345 -f`,
	Args: cobra.ExactArgs(1),
	RunE: runDraftDelete,
}

var emailDraftSendCmd = &cobra.Command{
	Use:   "send <uid>",
	Short: "Send a draft",
	Long: `Send an existing draft by its UID.

Examples:
  icloud email draft send 12345`,
	Args: cobra.ExactArgs(1),
	RunE: runDraftSend,
}

var (
	draftToFlag      string
	draftCCFlag      string
	draftSubjectFlag string
	draftBodyFlag    string
	draftFileFlag    string
	draftAttachFlag  []string
	draftClearFlag   bool
	draftLimitFlag   uint32
	draftForceFlag   bool
)

func init() {
	emailCmd.AddCommand(emailDraftCmd)
	emailDraftCmd.AddCommand(emailDraftCreateCmd)
	emailDraftCmd.AddCommand(emailDraftListCmd)
	emailDraftCmd.AddCommand(emailDraftGetCmd)
	emailDraftCmd.AddCommand(emailDraftUpdateCmd)
	emailDraftCmd.AddCommand(emailDraftDeleteCmd)
	emailDraftCmd.AddCommand(emailDraftSendCmd)

	emailDraftCreateCmd.Flags().StringVarP(&draftToFlag, "to", "t", "", "Recipient addresses (comma-separated)")
	emailDraftCreateCmd.Flags().StringVarP(&draftCCFlag, "cc", "c", "", "CC addresses (comma-separated)")
	emailDraftCreateCmd.Flags().StringVarP(&draftSubjectFlag, "subject", "s", "", "Email subject")
	emailDraftCreateCmd.Flags().StringVarP(&draftBodyFlag, "body", "B", "", "Email body text")
	emailDraftCreateCmd.Flags().StringVarP(&draftFileFlag, "file", "f", "", "Read body from file (.txt or .html)")
	emailDraftCreateCmd.Flags().StringArrayVar(&draftAttachFlag, "attach", nil, "Attach a file (repeat the flag for more files)")
	emailDraftCreateCmd.MarkFlagRequired("to")
	emailDraftCreateCmd.MarkFlagRequired("subject")

	emailDraftListCmd.Flags().Uint32VarP(&draftLimitFlag, "limit", "n", 20, "Number of drafts to list")

	emailDraftUpdateCmd.Flags().StringVarP(&draftToFlag, "to", "t", "", "New recipient addresses")
	emailDraftUpdateCmd.Flags().StringVarP(&draftCCFlag, "cc", "c", "", "New CC addresses")
	emailDraftUpdateCmd.Flags().StringVarP(&draftSubjectFlag, "subject", "s", "", "New subject")
	emailDraftUpdateCmd.Flags().StringVarP(&draftBodyFlag, "body", "B", "", "New body text")
	emailDraftUpdateCmd.Flags().StringVarP(&draftFileFlag, "file", "f", "", "Read new body from file (.txt or .html)")
	emailDraftUpdateCmd.Flags().StringArrayVar(&draftAttachFlag, "attach", nil, "Add an attachment (repeat the flag for more files)")
	emailDraftUpdateCmd.Flags().BoolVar(&draftClearFlag, "clear-attachments", false, "Remove the existing attachments before --attach is applied")

	emailDraftDeleteCmd.Flags().BoolVarP(&draftForceFlag, "force", "f", false, "Skip confirmation")
}

// printDraftUID prints the UID of a saved draft, or a plain message when the
// server did not report it.
func printDraftUID(action string, uid uint32) {
	if uid > 0 {
		fmt.Printf("%s with UID: %d\n", action, uid)
	} else {
		fmt.Printf("%s (UID not reported by the server)\n", action)
	}
}

func runDraftCreate(cmd *cobra.Command, args []string) error {
	if err := email.ValidateAttachments(draftAttachFlag); err != nil {
		return err
	}

	client, err := getEmailClient(emailAccountFlag)
	if err != nil {
		return err
	}

	opts := email.DraftOptions{
		To:          parseAddresses(draftToFlag),
		CC:          parseAddresses(draftCCFlag),
		Subject:     draftSubjectFlag,
		Body:        draftBodyFlag,
		BodyFile:    draftFileFlag,
		Attachments: draftAttachFlag,
	}

	uid, err := client.CreateDraft(opts)
	if err != nil {
		return fmt.Errorf("failed to create draft: %w", err)
	}

	printDraftUID("Draft created", uid)
	return nil
}

func runDraftList(cmd *cobra.Command, args []string) error {
	client, err := getEmailClient(emailAccountFlag)
	if err != nil {
		return err
	}

	drafts, err := client.ListDrafts(draftLimitFlag)
	if err != nil {
		return err
	}

	if emailOutputFlag == "json" {
		return outputEmailAsJSON(drafts)
	}

	return outputEmailList(drafts)
}

func runDraftGet(cmd *cobra.Command, args []string) error {
	uid, err := parseUID(args[0])
	if err != nil {
		return err
	}

	client, err := getEmailClient(emailAccountFlag)
	if err != nil {
		return err
	}

	draft, err := client.GetDraft(uid)
	if err != nil {
		return err
	}

	if emailOutputFlag == "json" {
		return outputEmailAsJSON(draft)
	}

	return outputEmailDetail(draft)
}

func runDraftUpdate(cmd *cobra.Command, args []string) error {
	uid, err := parseUID(args[0])
	if err != nil {
		return err
	}
	if err := email.ValidateAttachments(draftAttachFlag); err != nil {
		return err
	}

	client, err := getEmailClient(emailAccountFlag)
	if err != nil {
		return err
	}

	upd := email.DraftUpdate{
		To:               parseAddresses(draftToFlag),
		CC:               parseAddresses(draftCCFlag),
		Subject:          draftSubjectFlag,
		Body:             draftBodyFlag,
		BodyFile:         draftFileFlag,
		ClearAttachments: draftClearFlag,
		Attachments:      draftAttachFlag,
	}

	newUID, err := client.UpdateDraft(uid, upd)
	if err != nil {
		return fmt.Errorf("failed to update draft: %w", err)
	}

	printDraftUID("Draft updated", newUID)
	return nil
}

func runDraftDelete(cmd *cobra.Command, args []string) error {
	uid, err := parseUID(args[0])
	if err != nil {
		return err
	}

	if !draftForceFlag {
		fmt.Printf("Are you sure you want to delete draft %d? [y/N] ", uid)
		var response string
		fmt.Scanln(&response)
		if response != "y" && response != "Y" {
			fmt.Println("Cancelled")
			return nil
		}
	}

	client, err := getEmailClient(emailAccountFlag)
	if err != nil {
		return err
	}

	if err := client.DeleteDraft(uid); err != nil {
		return fmt.Errorf("failed to delete draft: %w", err)
	}

	fmt.Println("Draft deleted successfully")
	return nil
}

func runDraftSend(cmd *cobra.Command, args []string) error {
	uid, err := parseUID(args[0])
	if err != nil {
		return err
	}

	client, err := getEmailClient(emailAccountFlag)
	if err != nil {
		return err
	}

	if err := client.SendDraft(uid); err != nil {
		if !errors.Is(err, email.ErrSaveSent) {
			return fmt.Errorf("failed to send draft: %w", err)
		}
		fmt.Fprintf(os.Stderr, "Warning: %v\n", err)
	}

	fmt.Println("Draft sent successfully!")
	return nil
}
