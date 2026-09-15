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
	from     string
}

func load() config {
	c := config{
		host:     strings.TrimSpace(os.Getenv("SMTP_HOST")),
		port:     strings.TrimSpace(os.Getenv("SMTP_PORT")),
		username: strings.TrimSpace(os.Getenv("SMTP_USERNAME")),
		password: os.Getenv("SMTP_PASSWORD"),
		from:     strings.TrimSpace(os.Getenv("SMTP_FROM")),
	}
	if c.port == "" {
		c.port = "587"
	}
	if c.from == "" {
		c.from = c.username
	}
	return c
}

// Configured reports whether outbound mail will actually be delivered.
func Configured() bool {
	return load().host != ""
}

// Send delivers one plain-text message. Without SMTP configured the message is
// logged at WARN and nil is returned, so callers behave the same either way.
func Send(to, subject, body string) error {
	c := load()

	if c.host == "" {
		slog.Warn("SMTP_HOST is not set; message written to log instead of sent",
			"to", to, "subject", subject, "body", body)
		return nil
	}
	if c.from == "" {
		return errors.New("SMTP_FROM or SMTP_USERNAME must be set")
	}

	message := strings.Join([]string{
		"From: " + c.from,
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
