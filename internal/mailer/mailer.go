// Copyright 2014 Eryx <evorui at gmail dot com>, All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package mailer

import (
	"crypto/tls"
	"errors"
	"fmt"
	"html"
	"net"
	"net/smtp"
	"strings"
	"sync"
	"time"
)

const defaultTimeout = 15 * time.Second

var (
	// ErrNotFound is returned when no mailer is registered for a name.
	ErrNotFound = errors.New("no mailer found")

	// ErrEmptyRecipients is returned when Send receives no valid recipients.
	ErrEmptyRecipients = errors.New("no recipients specified")

	// ErrInvalidConfig is returned when Host or Port is empty.
	ErrInvalidConfig = errors.New("smtp host and port are required")

	// ErrInvalidHeader is returned when an email header field contains CR or LF.
	ErrInvalidHeader = errors.New("invalid header value")

	mailersMu sync.RWMutex
	mailers   = map[string]*Mailer{}
)

// Mailer sends email messages over SMTP with bounded network timeouts.
type Mailer struct {
	// Host is the SMTP server hostname or IP address.
	Host string

	// Port is the SMTP server TCP port.
	Port string

	// User is the SMTP authentication username and envelope sender address.
	User string

	// Pass is the SMTP authentication password.
	Pass string

	// Timeout bounds dialing and the SMTP session. Defaults to 15s when <= 0.
	Timeout time.Duration

	// auth holds the preconfigured SMTP PLAIN authenticator when User is set.
	auth smtp.Auth
}

// Register registers or updates a named mailer configuration.
// It is a no-op if an identical Host/Port/User/Pass mailer is already stored.
func Register(name, host, port, user, pass string) {
	mailersMu.Lock()
	defer mailersMu.Unlock()

	if ml, ok := mailers[name]; ok {
		if host == ml.Host &&
			port == ml.Port &&
			user == ml.User &&
			pass == ml.Pass {
			return
		}
	}

	mailers[name] = New(host, port, user, pass)
}

// Get returns the registered mailer for name.
func Get(name string) (*Mailer, error) {
	mailersMu.RLock()
	defer mailersMu.RUnlock()

	if v, ok := mailers[name]; ok {
		return v, nil
	}
	return nil, ErrNotFound
}

// New constructs a Mailer with default timeout and optional PLAIN auth.
func New(host, port, user, pass string) *Mailer {
	var auth smtp.Auth
	if user != "" {
		auth = smtp.PlainAuth("", user, pass, host)
	}
	return &Mailer{
		Host:    host,
		Port:    port,
		User:    user,
		Pass:    pass,
		Timeout: defaultTimeout,
		auth:    auth,
	}
}

func containsCRLF(s string) bool {
	return strings.ContainsAny(s, "\r\n")
}

func stripCRLF(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}

func parseRecipients(to string) ([]string, error) {
	parts := strings.Split(to, ";")
	rcpts := make([]string, 0, len(parts))
	for _, p := range parts {
		addr := strings.TrimSpace(p)
		if addr == "" {
			continue
		}
		if containsCRLF(addr) {
			return nil, ErrInvalidHeader
		}
		rcpts = append(rcpts, addr)
	}
	if len(rcpts) == 0 {
		return nil, ErrEmptyRecipients
	}
	return rcpts, nil
}

// Send delivers an email message to one or more semicolon-separated recipients.
func (m *Mailer) Send(to, subject, body string) error {
	if m == nil || m.Host == "" || m.Port == "" {
		return ErrInvalidConfig
	}
	if containsCRLF(m.User) {
		return ErrInvalidHeader
	}

	rcpts, err := parseRecipients(to)
	if err != nil {
		return err
	}

	safeSubject := stripCRLF(subject)

	mailType := "plain"
	if len(body) > 20 && strings.HasPrefix(body, "<html") {
		mailType = "html"
		if n := strings.Index(body, "<body"); n > 0 {
			body = `<!DOCTYPE html PUBLIC "-//W3C//DTD XHTML 1.0 Transitional//EN" "http://www.w3.org/TR/xhtml1/DTD/xhtml1-transitional.dtd">
<html xmlns="http://www.w3.org/1999/xhtml">
  <head>
    <meta http-equiv="Content-Type" content="text/html; charset=UTF-8" />
    <title>` + html.EscapeString(safeSubject) + `</title>
    <meta name="viewport" content="width=device-width, initial-scale=1.0"/>
  </head>
` + body[n:]
		}
	}

	var msg strings.Builder
	msg.WriteString("From: ")
	msg.WriteString(m.User)
	msg.WriteString(" <")
	msg.WriteString(m.User)
	msg.WriteString(">\r\n")
	msg.WriteString("To: ")
	msg.WriteString(strings.Join(rcpts, ", "))
	msg.WriteString("\r\n")
	msg.WriteString("Subject: ")
	msg.WriteString(safeSubject)
	msg.WriteString("\r\n")
	msg.WriteString("Content-Type: text/")
	msg.WriteString(mailType)
	msg.WriteString("; charset=UTF-8\r\n\r\n")
	msg.WriteString(body)

	timeout := m.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}

	addr := net.JoinHostPort(m.Host, m.Port)
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return err
	}
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}

	c, err := smtp.NewClient(conn, m.Host)
	if err != nil {
		return err
	}
	defer c.Close()

	if ok, _ := c.Extension("STARTTLS"); ok {
		if err := c.StartTLS(&tls.Config{ServerName: m.Host}); err != nil {
			return err
		}
	}

	auth := m.auth
	if auth == nil && m.User != "" {
		auth = smtp.PlainAuth("", m.User, m.Pass, m.Host)
	}
	if auth != nil {
		if ok, _ := c.Extension("AUTH"); ok {
			if err := c.Auth(auth); err != nil {
				return err
			}
		}
	}

	if err := c.Mail(m.User); err != nil {
		return err
	}
	for _, rcpt := range rcpts {
		if err := c.Rcpt(rcpt); err != nil {
			return err
		}
	}

	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := fmt.Fprint(w, msg.String()); err != nil {
		_ = w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}

	return c.Quit()
}
