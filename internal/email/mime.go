package email

import (
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"github.com/emersion/go-message"
	_ "github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
)

func getCacheDir() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get home directory: %w", err)
	}
	return filepath.Join(homeDir, ".cache", "icloud", "attachments"), nil
}

func ParseMIMEMessage(rawBody []byte, mailbox string, uid uint32) (textBody, htmlBody string, attachments []Attachment, err error) {
	p, err := readMIME(rawBody)
	if err != nil {
		if message.IsUnknownCharset(err) {
			return string(rawBody), "", nil, nil
		}
		return "", "", nil, fmt.Errorf("failed to create mail reader: %w", err)
	}

	if len(p.Files) == 0 {
		return p.Text, p.HTML, nil, nil
	}

	cacheDir, err := getCacheDir()
	if err != nil {
		return "", "", nil, err
	}
	attachmentDir := filepath.Join(cacheDir, sanitizeFilename(mailbox), fmt.Sprintf("%d", uid))
	if err := os.MkdirAll(attachmentDir, 0o755); err != nil {
		return p.Text, p.HTML, nil, nil
	}

	for _, f := range p.Files {
		filePath := filepath.Join(attachmentDir, sanitizeFilename(f.Filename))
		if err := os.WriteFile(filePath, f.Data, 0o644); err != nil {
			continue
		}
		attachments = append(attachments, Attachment{
			Filename:    f.Filename,
			ContentType: f.ContentType,
			Size:        int64(len(f.Data)),
			Path:        filePath,
		})
	}

	return p.Text, p.HTML, attachments, nil
}

func decodeFilename(filename string) string {
	dec := new(mime.WordDecoder)
	decoded, err := dec.DecodeHeader(filename)
	if err != nil {
		return filename
	}
	return decoded
}

func sanitizeFilename(name string) string {
	replacer := strings.NewReplacer(
		"/", "_",
		"\\", "_",
		":", "_",
		"*", "_",
		"?", "_",
		"\"", "_",
		"<", "_",
		">", "_",
		"|", "_",
		"\x00", "_",
	)
	sanitized := replacer.Replace(name)
	sanitized = strings.TrimSpace(sanitized)
	if sanitized == "" {
		sanitized = "unnamed"
	}
	return sanitized
}

func isMediaType(contentType string) bool {
	return strings.HasPrefix(contentType, "image/") ||
		strings.HasPrefix(contentType, "audio/") ||
		strings.HasPrefix(contentType, "video/") ||
		strings.HasPrefix(contentType, "application/")
}

func getFilenameFromParams(params map[string]string, h *mail.InlineHeader) string {
	if params["name"] != "" {
		return decodeFilename(params["name"])
	}

	_, dispParams, err := h.ContentDisposition()
	if err == nil && dispParams["filename"] != "" {
		return decodeFilename(dispParams["filename"])
	}

	return ""
}

func getExtensionForContentType(contentType string) string {
	switch {
	case strings.HasPrefix(contentType, "image/jpeg"):
		return ".jpg"
	case strings.HasPrefix(contentType, "image/png"):
		return ".png"
	case strings.HasPrefix(contentType, "image/gif"):
		return ".gif"
	case strings.HasPrefix(contentType, "image/webp"):
		return ".webp"
	case strings.HasPrefix(contentType, "application/pdf"):
		return ".pdf"
	default:
		return ""
	}
}
