package notify

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"math/big"
	"mime"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeSMTPMessage struct {
	from string
	to   []string
	data string
}

type fakeSMTPOptions struct {
	implicitTLS bool
	startTLS    bool
	failAuth    bool
	username    string
	password    string
}

type fakeSMTPServer struct {
	t           *testing.T
	listener    net.Listener
	tlsConfig   *tls.Config
	implicitTLS bool
	startTLS    bool
	failAuth    bool
	username    string
	password    string
	mu          sync.Mutex
	messages    []fakeSMTPMessage
}

func startFakeSMTPServer(t *testing.T, opts fakeSMTPOptions) *fakeSMTPServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake smtp: %v", err)
	}
	s := &fakeSMTPServer{
		t:           t,
		listener:    ln,
		implicitTLS: opts.implicitTLS,
		startTLS:    opts.startTLS,
		failAuth:    opts.failAuth,
		username:    opts.username,
		password:    opts.password,
	}
	if opts.implicitTLS || opts.startTLS {
		s.tlsConfig = newTestTLSConfig(t)
	}
	go s.acceptLoop()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *fakeSMTPServer) port() int {
	return s.listener.Addr().(*net.TCPAddr).Port
}

func (s *fakeSMTPServer) acceptLoop() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		go s.handle(conn)
	}
}

func (s *fakeSMTPServer) handle(raw net.Conn) {
	defer raw.Close()
	conn := raw
	usingTLS := false
	if s.implicitTLS {
		tlsConn := tls.Server(raw, s.tlsConfig)
		if err := tlsConn.Handshake(); err != nil {
			return
		}
		conn = tlsConn
		usingTLS = true
	}
	reader := bufio.NewReader(conn)
	writer := bufio.NewWriter(conn)
	writeLine := func(line string) bool {
		if _, err := writer.WriteString(line + "\r\n"); err != nil {
			return false
		}
		return writer.Flush() == nil
	}
	if !writeLine("220 fake ESMTP ready") {
		return
	}

	var from string
	var to []string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"):
			if s.startTLS && !usingTLS {
				writeLine("250-fake")
				writeLine("250-STARTTLS")
				writeLine("250 AUTH PLAIN")
			} else {
				writeLine("250-fake")
				writeLine("250 AUTH PLAIN")
			}
		case strings.HasPrefix(upper, "HELO"):
			writeLine("250 fake")
		case upper == "STARTTLS":
			writeLine("220 2.0.0 Ready to start TLS")
			tlsConn := tls.Server(conn, s.tlsConfig)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			reader = bufio.NewReader(conn)
			writer = bufio.NewWriter(conn)
			usingTLS = true
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			parts := strings.Fields(line)
			ok := false
			if len(parts) == 3 && !s.failAuth {
				decoded, err := base64.StdEncoding.DecodeString(parts[2])
				if err == nil && string(decoded) == "\x00"+s.username+"\x00"+s.password {
					ok = true
				}
			}
			if ok {
				writeLine("235 2.7.0 Authentication successful")
			} else {
				writeLine("535 5.7.8 Authentication failed")
			}
		case strings.HasPrefix(upper, "MAIL FROM:"):
			from = smtpEnvelopeAddress(line[len("MAIL FROM:"):])
			writeLine("250 2.1.0 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			to = append(to, smtpEnvelopeAddress(line[len("RCPT TO:"):]))
			writeLine("250 2.1.5 OK")
		case upper == "DATA":
			writeLine("354 End data with <CR><LF>.<CR><LF>")
			var b strings.Builder
			for {
				dataLine, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if dataLine == ".\r\n" || dataLine == ".\n" {
					break
				}
				if strings.HasPrefix(dataLine, "..") {
					dataLine = dataLine[1:]
				}
				b.WriteString(dataLine)
			}
			s.mu.Lock()
			s.messages = append(s.messages, fakeSMTPMessage{
				from: from,
				to:   append([]string(nil), to...),
				data: b.String(),
			})
			s.mu.Unlock()
			from = ""
			to = nil
			writeLine("250 2.0.0 OK queued")
		case upper == "RSET":
			from = ""
			to = nil
			writeLine("250 OK")
		case upper == "QUIT":
			writeLine("221 2.0.0 Bye")
			return
		default:
			writeLine("250 OK")
		}
	}
}

func (s *fakeSMTPServer) snapshot() []fakeSMTPMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]fakeSMTPMessage(nil), s.messages...)
}

func smtpEnvelopeAddress(value string) string {
	value = strings.TrimSpace(value)
	if i := strings.IndexByte(value, ' '); i >= 0 {
		value = value[:i]
	}
	value = strings.TrimPrefix(value, "<")
	value = strings.TrimSuffix(value, ">")
	return value
}

func newTestTLSConfig(t *testing.T) *tls.Config {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate test key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create test certificate: %v", err)
	}
	return &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		MinVersion:   tls.VersionTLS12,
	}
}

func insecureTestTLSConfig() *tls.Config {
	return &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12}
}

func splitSMTPMessage(t *testing.T, data string) (string, string) {
	t.Helper()
	idx := strings.Index(data, "\r\n\r\n")
	if idx < 0 {
		t.Fatalf("message has no header/body separator: %q", data)
	}
	return data[:idx], data[idx+4:]
}

func smtpHeader(headers, name string) string {
	prefix := name + ": "
	for _, line := range strings.Split(headers, "\r\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	return ""
}

func decodeSMTPBody(t *testing.T, body string) string {
	t.Helper()
	compact := strings.NewReplacer("\r\n", "", "\n", "").Replace(body)
	decoded, err := base64.StdEncoding.DecodeString(compact)
	if err != nil {
		t.Fatalf("decode base64 body: %v", err)
	}
	return string(decoded)
}

func TestSMTPChannelSendImplicitTLS(t *testing.T) {
	const (
		username = "sender@qq.com"
		password = "qq-auth-code"
	)
	srv := startFakeSMTPServer(t, fakeSMTPOptions{
		implicitTLS: true,
		username:    username,
		password:    password,
	})
	ch, err := newSMTPChannel(SMTPConfig{
		Host:     "127.0.0.1",
		Port:     srv.port(),
		Username: username,
		Password: password,
		From:     username,
		To:       []string{"me@qq.com", "other@163.com"},
		Security: "ssl",
	}, insecureTestTLSConfig())
	if err != nil {
		t.Fatalf("newSMTPChannel: %v", err)
	}
	if err := ch.Send(context.Background(), sampleReport()); err != nil {
		t.Fatalf("Send: %v", err)
	}
	messages := srv.snapshot()
	if len(messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(messages))
	}
	msg := messages[0]
	if msg.from != username {
		t.Errorf("envelope from = %q, want %q", msg.from, username)
	}
	wantTo := []string{"me@qq.com", "other@163.com"}
	if !reflect.DeepEqual(msg.to, wantTo) {
		t.Errorf("envelope to = %#v, want %#v", msg.to, wantTo)
	}
	headers, body := splitSMTPMessage(t, msg.data)
	if got := smtpHeader(headers, "From"); got != username {
		t.Errorf("From header = %q, want %q", got, username)
	}
	if got := smtpHeader(headers, "To"); got != "me@qq.com, other@163.com" {
		t.Errorf("To header = %q", got)
	}
	subject := smtpHeader(headers, "Subject")
	decodedSubject, err := new(mime.WordDecoder).DecodeHeader(subject)
	if err != nil {
		t.Fatalf("decode subject %q: %v", subject, err)
	}
	if decodedSubject != "OpsFlow 发布验证失败 - deploy-app" {
		t.Errorf("Subject = %q", decodedSubject)
	}
	if got := smtpHeader(headers, "Content-Transfer-Encoding"); got != "base64" {
		t.Errorf("Content-Transfer-Encoding = %q, want base64", got)
	}
	if got := smtpHeader(headers, "MIME-Version"); got != "1.0" {
		t.Errorf("MIME-Version = %q, want 1.0", got)
	}
	text := decodeSMTPBody(t, body)
	if !strings.Contains(text, "OpsFlow 发布验证失败 - deploy-app") {
		t.Errorf("body missing title: %q", text)
	}
	if !strings.Contains(text, "工作流执行失败，失败步骤：readiness") {
		t.Errorf("body missing failure reason: %q", text)
	}
}

func TestSMTPChannelSendStartTLS(t *testing.T) {
	srv := startFakeSMTPServer(t, fakeSMTPOptions{
		startTLS: true,
		username: "sender@qq.com",
		password: "qq-auth-code",
	})
	ch, err := newSMTPChannel(SMTPConfig{
		Host:     "127.0.0.1",
		Port:     srv.port(),
		Username: "sender@qq.com",
		Password: "qq-auth-code",
		To:       []string{"me@qq.com"},
		Security: "starttls",
	}, insecureTestTLSConfig())
	if err != nil {
		t.Fatalf("newSMTPChannel: %v", err)
	}
	if err := ch.Send(context.Background(), sampleReport()); err != nil {
		t.Fatalf("Send: %v", err)
	}
	messages := srv.snapshot()
	if len(messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(messages))
	}
	if messages[0].from != "sender@qq.com" {
		t.Errorf("envelope from = %q, want default username", messages[0].from)
	}
}

func TestSMTPChannelPlainLocalAndWiring(t *testing.T) {
	srv := startFakeSMTPServer(t, fakeSMTPOptions{
		username: "sender@example.com",
		password: "local-password",
	})
	svc, err := New(Config{
		Enabled:  true,
		OnStatus: []string{"FAILED"},
		Timeout:  2 * time.Second,
		SMTP: SMTPConfig{
			Host:     "127.0.0.1",
			Port:     srv.port(),
			Username: "sender@example.com",
			Password: "local-password",
			To:       []string{"me@example.com"},
			Security: "none",
		},
	}, discardLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if len(svc.channels) != 1 || svc.channels[0].Name() != "smtp" {
		t.Fatalf("channels = %#v, want single smtp channel", svc.channels)
	}
	svc.Notify(context.Background(), sampleReport())
	messages := srv.snapshot()
	if len(messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(messages))
	}
	if messages[0].from != "sender@example.com" {
		t.Errorf("envelope from = %q, want username default", messages[0].from)
	}
	if !reflect.DeepEqual(messages[0].to, []string{"me@example.com"}) {
		t.Errorf("envelope to = %#v", messages[0].to)
	}
}

func TestSMTPChannelAuthFailureDoesNotLeakPassword(t *testing.T) {
	const secret = "super-secret-auth-code"
	srv := startFakeSMTPServer(t, fakeSMTPOptions{
		failAuth: true,
		username: "sender@qq.com",
		password: "different-password",
	})
	ch, err := newSMTPChannel(SMTPConfig{
		Host:     "127.0.0.1",
		Port:     srv.port(),
		Username: "sender@qq.com",
		Password: secret,
		To:       []string{"me@qq.com"},
		Security: "none",
	}, nil)
	if err != nil {
		t.Fatalf("newSMTPChannel: %v", err)
	}
	err = ch.Send(context.Background(), sampleReport())
	if err == nil {
		t.Fatal("Send() error = nil, want auth failure")
	}
	if !strings.Contains(err.Error(), "smtp auth") {
		t.Errorf("Send() error = %v, want smtp auth error", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("Send() error leaks password: %v", err)
	}
	if len(srv.snapshot()) != 0 {
		t.Errorf("unexpected delivered messages on auth failure")
	}
}

func TestSMTPChannelValidationAndDefaults(t *testing.T) {
	base := SMTPConfig{
		Host:     "smtp.qq.com",
		Username: "sender@qq.com",
		Password: "auth-code",
		To:       []string{"me@qq.com"},
	}
	t.Run("defaults to ssl and port 465", func(t *testing.T) {
		ch, err := newSMTPChannel(base, nil)
		if err != nil {
			t.Fatalf("newSMTPChannel: %v", err)
		}
		if ch.port != 465 || ch.security != "ssl" {
			t.Errorf("port=%d security=%q, want 465/ssl", ch.port, ch.security)
		}
		if ch.fromAddr != "sender@qq.com" {
			t.Errorf("fromAddr = %q, want username", ch.fromAddr)
		}
		if ch.tlsConfig.ServerName != "smtp.qq.com" || ch.tlsConfig.MinVersion != tls.VersionTLS12 {
			t.Errorf("unexpected tls config: %+v", ch.tlsConfig)
		}
	})
	t.Run("non-465 port defaults to starttls", func(t *testing.T) {
		cfg := base
		cfg.Port = 587
		ch, err := newSMTPChannel(cfg, nil)
		if err != nil {
			t.Fatalf("newSMTPChannel: %v", err)
		}
		if ch.security != "starttls" {
			t.Errorf("security = %q, want starttls", ch.security)
		}
	})
	t.Run("display name from address is normalized", func(t *testing.T) {
		cfg := base
		cfg.From = "OpsFlow <opsflow@qq.com>"
		ch, err := newSMTPChannel(cfg, nil)
		if err != nil {
			t.Fatalf("newSMTPChannel: %v", err)
		}
		if ch.fromAddr != "opsflow@qq.com" {
			t.Errorf("fromAddr = %q, want opsflow@qq.com", ch.fromAddr)
		}
	})
	t.Run("nil report", func(t *testing.T) {
		ch, err := newSMTPChannel(base, nil)
		if err != nil {
			t.Fatalf("newSMTPChannel: %v", err)
		}
		if err := ch.Send(context.Background(), nil); err == nil {
			t.Error("Send(nil) error = nil, want error")
		}
	})

	invalid := []struct {
		name    string
		mutate  func(cfg *SMTPConfig)
		wantErr string
	}{
		{"missing host", func(c *SMTPConfig) { c.Host = "" }, "smtp host"},
		{"missing username", func(c *SMTPConfig) { c.Username = "" }, "smtp username"},
		{"missing password", func(c *SMTPConfig) { c.Password = "" }, "smtp password"},
		{"missing recipients", func(c *SMTPConfig) { c.To = nil }, "at least one recipient"},
		{"port out of range", func(c *SMTPConfig) { c.Port = 70000 }, "out of range"},
		{"unsupported security", func(c *SMTPConfig) { c.Security = "plain" }, "security"},
		{"invalid from", func(c *SMTPConfig) { c.From = "not-an-email" }, "from address"},
		{"invalid recipient", func(c *SMTPConfig) { c.To = []string{"bad@", "ok@qq.com"} }, "recipient address"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			cfg.To = []string{"me@qq.com"}
			tc.mutate(&cfg)
			_, err := newSMTPChannel(cfg, nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("newSMTPChannel() error = %v, want containing %q", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), "auth-code") {
				t.Errorf("error leaks password: %v", err)
			}
		})
	}
}

func TestSMTPChannelDialAndContextErrors(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	ch, err := newSMTPChannel(SMTPConfig{
		Host:     "127.0.0.1",
		Port:     port,
		Username: "u@example.com",
		Password: "p",
		To:       []string{"to@example.com"},
		Security: "none",
	}, nil)
	if err != nil {
		t.Fatalf("newSMTPChannel: %v", err)
	}
	if err := ch.Send(context.Background(), sampleReport()); err == nil || !strings.Contains(err.Error(), "smtp dial") {
		t.Errorf("Send() dial error = %v, want smtp dial error", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := ch.Send(ctx, sampleReport()); err == nil {
		t.Error("Send(canceled ctx) error = nil, want error")
	}
}
