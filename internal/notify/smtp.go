package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"opsflow/internal/report"
)

// smtpBodyLimit caps the rendered report body included in an email.
const smtpBodyLimit = 64 * 1024

// SMTPChannel delivers health reports by email over SMTP.
// It supports implicit TLS ("ssl", e.g. QQ mail port 465), STARTTLS
// ("starttls", e.g. port 587) and plain connections ("none", local testing).
type SMTPChannel struct {
	host      string
	port      int
	username  string
	password  string
	fromAddr  string
	toAddrs   []string
	security  string
	tlsConfig *tls.Config
	now       func() time.Time
}

func smtpConfigured(cfg SMTPConfig) bool {
	return strings.TrimSpace(cfg.Host) != "" ||
		cfg.Port != 0 ||
		strings.TrimSpace(cfg.Username) != "" ||
		strings.TrimSpace(cfg.Password) != "" ||
		strings.TrimSpace(cfg.From) != "" ||
		len(cfg.To) > 0 ||
		strings.TrimSpace(cfg.Security) != ""
}

func newSMTPChannel(cfg SMTPConfig, tlsConfig *tls.Config) (*SMTPChannel, error) {
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return nil, errors.New("smtp host is required")
	}
	username := strings.TrimSpace(cfg.Username)
	if username == "" {
		return nil, errors.New("smtp username is required")
	}
	password := strings.TrimSpace(cfg.Password)
	if password == "" {
		return nil, errors.New("smtp password is required")
	}
	if len(cfg.To) == 0 {
		return nil, errors.New("smtp requires at least one recipient")
	}
	port := cfg.Port
	if port == 0 {
		port = 465
	}
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("smtp port %d is out of range", port)
	}
	security := strings.ToLower(strings.TrimSpace(cfg.Security))
	if security == "" {
		if port == 465 {
			security = "ssl"
		} else {
			security = "starttls"
		}
	}
	switch security {
	case "ssl", "starttls", "none":
	default:
		return nil, fmt.Errorf("smtp security %q is not supported (allowed: ssl, starttls, none)", security)
	}

	from := strings.TrimSpace(cfg.From)
	if from == "" {
		from = username
	}
	fromAddr, err := parseSMTPAddress(from)
	if err != nil {
		return nil, fmt.Errorf("invalid smtp from address: %w", err)
	}
	toAddrs := make([]string, 0, len(cfg.To))
	for _, raw := range cfg.To {
		addr, err := parseSMTPAddress(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid smtp recipient address: %w", err)
		}
		toAddrs = append(toAddrs, addr)
	}

	var tlsCfg *tls.Config
	if tlsConfig != nil {
		tlsCfg = tlsConfig.Clone()
	} else {
		tlsCfg = &tls.Config{}
	}
	if tlsCfg.ServerName == "" {
		tlsCfg.ServerName = host
	}
	if tlsCfg.MinVersion == 0 {
		tlsCfg.MinVersion = tls.VersionTLS12
	}

	return &SMTPChannel{
		host:      host,
		port:      port,
		username:  username,
		password:  password,
		fromAddr:  fromAddr,
		toAddrs:   toAddrs,
		security:  security,
		tlsConfig: tlsCfg,
		now:       time.Now,
	}, nil
}

func parseSMTPAddress(raw string) (string, error) {
	parsed, err := mail.ParseAddress(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	if parsed.Address == "" {
		return "", errors.New("address is empty")
	}
	return parsed.Address, nil
}

// Name returns the channel name used in logs.
func (c *SMTPChannel) Name() string { return "smtp" }

// Send renders the report as a UTF-8 email and delivers it over SMTP.
func (c *SMTPChannel) Send(ctx context.Context, rep *report.Report) error {
	if rep == nil {
		return errors.New("report is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	message := c.buildMessage(rep)

	address := net.JoinHostPort(c.host, strconv.Itoa(c.port))
	dialer := &net.Dialer{}
	var (
		conn net.Conn
		err  error
	)
	if c.security == "ssl" {
		tlsDialer := &tls.Dialer{NetDialer: dialer, Config: c.tlsConfig}
		conn, err = tlsDialer.DialContext(ctx, "tcp", address)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", address)
	}
	if err != nil {
		return fmt.Errorf("smtp dial %s: %w", address, err)
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	// Unblock blocked SMTP reads/writes when the context is cancelled early.
	stopCancel := context.AfterFunc(ctx, func() {
		_ = conn.SetDeadline(time.Now())
	})
	defer stopCancel()

	client, err := smtp.NewClient(conn, c.host)
	if err != nil {
		return fmt.Errorf("smtp handshake: %w", err)
	}
	defer client.Close()

	if c.security == "starttls" {
		if err := client.StartTLS(c.tlsConfig); err != nil {
			return fmt.Errorf("smtp starttls: %w", err)
		}
	}
	if err := client.Auth(smtp.PlainAuth("", c.username, c.password, c.host)); err != nil {
		return fmt.Errorf("smtp auth: %w", err)
	}
	if err := client.Mail(c.fromAddr); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	for _, rcpt := range c.toAddrs {
		if err := client.Rcpt(rcpt); err != nil {
			return fmt.Errorf("smtp rcpt to %s: %w", rcpt, err)
		}
	}
	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err := writer.Write(message); err != nil {
		_ = writer.Close()
		return fmt.Errorf("smtp write message: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("smtp finish message: %w", err)
	}
	// The message is accepted once DATA is closed; QUIT errors are not delivery failures.
	_ = client.Quit()
	return nil
}

func (c *SMTPChannel) buildMessage(rep *report.Report) []byte {
	title := reportTitle(rep)
	body := renderMarkdown(rep, smtpBodyLimit)

	var b bytes.Buffer
	fmt.Fprintf(&b, "From: %s\r\n", c.fromAddr)
	fmt.Fprintf(&b, "To: %s\r\n", strings.Join(c.toAddrs, ", "))
	fmt.Fprintf(&b, "Subject: %s\r\n", mime.QEncoding.Encode("UTF-8", title))
	fmt.Fprintf(&b, "Date: %s\r\n", c.now().Format(time.RFC1123Z))
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("\r\n")

	encoded := base64.StdEncoding.EncodeToString([]byte(body))
	for len(encoded) > 76 {
		b.WriteString(encoded[:76])
		b.WriteString("\r\n")
		encoded = encoded[76:]
	}
	b.WriteString(encoded)
	b.WriteString("\r\n")
	return b.Bytes()
}
