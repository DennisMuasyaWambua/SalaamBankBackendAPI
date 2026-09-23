// Package mail sends the few transactional messages the service needs over
// SMTP. It is configured entirely from the environment; when SMTP_HOST is
// unset, messages are written to the log instead so the flows that depend on
// them still work on a developer machine or before the mailbox is provisioned.
package mail

import (
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"net/smtp"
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
