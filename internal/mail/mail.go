// Package mail sends the few transactional messages the service needs over
// SMTP. It is configured entirely from the environment; when SMTP_HOST is
// unset, messages are written to the log instead so the flows that depend on
// them still work on a developer machine or before the mailbox is provisioned.
package mail

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"strings"
	"time"
)

type config struct {
	host     string
	port     string
	username string
	password string
	// from is the bare address used as the envelope sender and, when the
	// sender was given with a display name, fromHeader carries that name for
	// the message header: "Salaam Fund Management <no-reply@example.com>".
	from       string
	fromHeader string
}

func load() (config, error) {
	c := config{
		host:     strings.TrimSpace(os.Getenv("SMTP_HOST")),
		port:     strings.TrimSpace(os.Getenv("SMTP_PORT")),
		username: strings.TrimSpace(os.Getenv("SMTP_USERNAME")),
		password: os.Getenv("SMTP_PASSWORD"),
	}
	if c.port == "" {
		c.port = "587"
	}

	from := strings.TrimSpace(os.Getenv("SMTP_FROM"))
	if from == "" {
		from = c.username
	}
	if from != "" {
		address, header, err := splitSender(from)
		if err != nil {
			return c, err
		}
		c.from, c.fromHeader = address, header
	}
	return c, nil
}

// splitSender accepts either a bare address or "Display Name <address>" and
// returns the bare address for the SMTP envelope — a MAIL FROM with a name in
// it is a syntax error — alongside the full form for the From header. A bare
// address comes back unchanged in both positions.
func splitSender(raw string) (address, header string, err error) {
	parsed, err := mail.ParseAddress(raw)
	if err != nil {
		return "", "", fmt.Errorf("SMTP_FROM %q is not a valid address: %w", raw, err)
	}
	if parsed.Name == "" {
		return parsed.Address, parsed.Address, nil
	}
	return parsed.Address, parsed.String(), nil
}

// Configured reports whether outbound mail will actually be delivered.
func Configured() bool {
	c, err := load()
	return err == nil && c.host != ""
}

// CheckConfiguration surfaces a malformed sender at boot rather than on the
// first reset request. An unset SMTP_HOST is not an error: mail is logged.
func CheckConfiguration() error {
	_, err := load()
	return err
}

// Send delivers one plain-text message. Without SMTP configured the message is
// logged at WARN and nil is returned, so callers behave the same either way.
func Send(to, subject, body string) error {
	c, err := load()
	if err != nil {
		return err
	}

	if c.host == "" {
		slog.Warn("SMTP_HOST is not set; message written to log instead of sent",
			"to", to, "subject", subject, "body", body)
		return nil
	}
	if c.from == "" {
		return errors.New("SMTP_FROM or SMTP_USERNAME must be set")
	}

	message := strings.Join([]string{
		"From: " + c.fromHeader,
		"To: " + to,
		"Subject: " + subject,
		"Date: " + time.Now().Format(time.RFC1123Z),
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"",
		body,
	}, "\r\n")

	return deliver(c, to, message)
}

// Attachment is one file carried alongside a message sent with
// SendWithAttachment, e.g. a generated PDF statement.
type Attachment struct {
	Filename    string
	ContentType string
	Data        []byte
}

// SendWithAttachment delivers one message with a plain-text body plus one or
// more file attachments, as a multipart/mixed MIME message. Behaves the same
// as Send when SMTP is unconfigured: logged at WARN, not sent.
func SendWithAttachment(to, subject, body string, attachments ...Attachment) error {
	c, err := load()
	if err != nil {
		return err
	}

	if c.host == "" {
		slog.Warn("SMTP_HOST is not set; message written to log instead of sent",
			"to", to, "subject", subject, "body", body, "attachments", len(attachments))
		return nil
	}
	if c.from == "" {
		return errors.New("SMTP_FROM or SMTP_USERNAME must be set")
	}

	message, err := buildMultipartMessage(c, to, subject, body, attachments)
	if err != nil {
		return err
	}

	return deliver(c, to, message)
}

// buildMultipartMessage assembles the full RFC message — headers plus a
// multipart/mixed body carrying the text part and every attachment,
// base64-encoded — ready to hand to deliver.
func buildMultipartMessage(c config, to, subject, body string, attachments []Attachment) (string, error) {
	var parts bytes.Buffer
	writer := multipart.NewWriter(&parts)

	textPart, err := writer.CreatePart(textproto.MIMEHeader{
		"Content-Type": {"text/plain; charset=UTF-8"},
	})
	if err != nil {
		return "", err
	}
	if _, err := textPart.Write([]byte(body)); err != nil {
		return "", err
	}

	for _, a := range attachments {
		contentType := a.ContentType
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		part, err := writer.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {contentType},
			"Content-Transfer-Encoding": {"base64"},
			"Content-Disposition":       {fmt.Sprintf(`attachment; filename="%s"`, a.Filename)},
		})
		if err != nil {
			return "", err
		}
		if _, err := part.Write(base64Wrap(a.Data)); err != nil {
			return "", err
		}
	}

	if err := writer.Close(); err != nil {
		return "", err
	}

	headers := strings.Join([]string{
		"From: " + c.fromHeader,
		"To: " + to,
		"Subject: " + subject,
		"Date: " + time.Now().Format(time.RFC1123Z),
		"MIME-Version: 1.0",
		`Content-Type: multipart/mixed; boundary="` + writer.Boundary() + `"`,
	}, "\r\n")

	return headers + "\r\n\r\n" + parts.String(), nil
}

// base64Wrap encodes data as base64, wrapped at 76 characters per line as
// RFC 2045 requires for a Content-Transfer-Encoding of base64.
func base64Wrap(data []byte) []byte {
	const lineLength = 76
	encoded := base64.StdEncoding.EncodeToString(data)
	var buf bytes.Buffer
	for i := 0; i < len(encoded); i += lineLength {
		end := min(i+lineLength, len(encoded))
		buf.WriteString(encoded[i:end])
		buf.WriteString("\r\n")
	}
	return buf.Bytes()
}

// deliver sends the fully-built RFC message over SMTP, choosing implicit TLS
// for port 465 and STARTTLS (via smtp.SendMail) for everything else.
func deliver(c config, to, message string) error {
	var auth smtp.Auth
	if c.username != "" {
		auth = smtp.PlainAuth("", c.username, c.password, c.host)
	}

	address := net.JoinHostPort(c.host, c.port)

	// 465 is implicit TLS; everything else starts in the clear and upgrades
	// with STARTTLS, which smtp.SendMail does on its own when offered.
	if c.port != "465" {
		return smtp.SendMail(address, auth, c.from, []string{to}, []byte(message))
	}

	conn, err := tls.Dial("tcp", address, &tls.Config{ServerName: c.host})
	if err != nil {
		return err
	}
	client, err := smtp.NewClient(conn, c.host)
	if err != nil {
		return err
	}
	defer client.Close()

	if auth != nil {
		if err := client.Auth(auth); err != nil {
			return err
		}
	}
	if err := client.Mail(c.from); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := fmt.Fprint(writer, message); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	return client.Quit()
}
