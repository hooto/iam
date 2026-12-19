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
	"bufio"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type capturedMail struct {
	auth string
	from string
	rcpt []string
	data string
}

type mockSMTPServer struct {
	addr     string
	ln       net.Listener
	wg       sync.WaitGroup
	mu       sync.Mutex
	messages []capturedMail
	conns    map[net.Conn]struct{}
	hang     bool
}

func startMockSMTPServer(t *testing.T, hang bool) *mockSMTPServer {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock smtp: %v", err)
	}

	s := &mockSMTPServer{
		addr:  ln.Addr().String(),
		ln:    ln,
		conns: make(map[net.Conn]struct{}),
		hang:  hang,
	}

	s.wg.Add(1)
	go s.serve()

	t.Cleanup(func() {
		_ = s.ln.Close()
		s.mu.Lock()
		for c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
		s.wg.Wait()
	})

	return s
}

func (s *mockSMTPServer) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()

		s.wg.Add(1)
		go s.handleConn(conn)
	}
}

func (s *mockSMTPServer) handleConn(conn net.Conn) {
	defer s.wg.Done()
	defer func() {
		s.mu.Lock()
		delete(s.conns, conn)
		s.mu.Unlock()
		_ = conn.Close()
	}()

	if s.hang {
		// Wait until test cleanup closes the connection.
		buf := make([]byte, 1)
		_, _ = conn.Read(buf)
		return
	}

	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
	writeLine := func(line string) {
		_, _ = fmt.Fprintf(rw, "%s\r\n", line)
		_ = rw.Flush()
	}

	writeLine("220 127.0.0.1 ESMTP Mock")

	var msg capturedMail
	for {
		line, err := rw.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(line)

		switch {
		case strings.HasPrefix(upper, "EHLO "):
			writeLine("250-127.0.0.1")
			writeLine("250 AUTH PLAIN")
		case strings.HasPrefix(upper, "HELO "):
			writeLine("250 127.0.0.1")
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			payload := strings.TrimSpace(line[len("AUTH PLAIN"):])
			if payload == "" {
				writeLine("334 ")
				payload, err = rw.ReadString('\n')
				if err != nil {
					return
				}
				payload = strings.TrimRight(payload, "\r\n")
			}
			decoded, err := base64.StdEncoding.DecodeString(payload)
			if err != nil {
				writeLine("535 invalid base64")
				continue
			}
			msg.auth = string(decoded)
			writeLine("235 2.7.0 Authentication successful")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			msg.from = strings.TrimSpace(line[len("MAIL FROM:"):])
			writeLine("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			msg.rcpt = append(msg.rcpt, strings.TrimSpace(line[len("RCPT TO:"):]))
			writeLine("250 OK")
		case upper == "DATA":
			writeLine("354 Start mail input")
			var data strings.Builder
			for {
				dline, err := rw.ReadString('\n')
				if err != nil {
					return
				}
				if dline == ".\r\n" || dline == ".\n" {
					break
				}
				data.WriteString(dline)
			}
			msg.data = data.String()
			s.mu.Lock()
			s.messages = append(s.messages, msg)
			s.mu.Unlock()
			msg = capturedMail{}
			writeLine("250 OK queued")
		case upper == "QUIT":
			writeLine("221 Bye")
			return
		default:
			writeLine("250 OK")
		}
	}
}

func (s *mockSMTPServer) hostPort(t *testing.T) (string, string) {
	t.Helper()
	host, port, err := net.SplitHostPort(s.addr)
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}
	return host, port
}

func (s *mockSMTPServer) captured() []capturedMail {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]capturedMail, len(s.messages))
	copy(out, s.messages)
	return out
}

func resetRegistry(t *testing.T) {
	t.Helper()
	mailersMu.Lock()
	prev := mailers
	mailers = map[string]*Mailer{}
	mailersMu.Unlock()
	t.Cleanup(func() {
		mailersMu.Lock()
		mailers = prev
		mailersMu.Unlock()
	})
}

func TestRegistry(t *testing.T) {
	resetRegistry(t)

	if _, err := Get("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get(missing) err = %v, want %v", err, ErrNotFound)
	}

	Register("def", "127.0.0.1", "2525", "u@example.com", "p1")
	m1, err := Get("def")
	if err != nil {
		t.Fatalf("Get(def) err: %v", err)
	}

	// Re-registering with identical config keeps the same instance.
	Register("def", "127.0.0.1", "2525", "u@example.com", "p1")
	m2, err := Get("def")
	if err != nil {
		t.Fatalf("second Get(def) err: %v", err)
	}
	if m1 != m2 {
		t.Fatal("expected identical config to retain existing mailer pointer")
	}

	// Changing config replaces the instance.
	Register("def", "127.0.0.1", "2526", "u@example.com", "p2")
	m3, err := Get("def")
	if err != nil {
		t.Fatalf("third Get(def) err: %v", err)
	}
	if m3 == m1 || m3.Port != "2526" || m3.Pass != "p2" {
		t.Fatalf("expected updated mailer, got %+v", m3)
	}
}

func TestRegistryConcurrent(t *testing.T) {
	resetRegistry(t)

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				port := "2525"
				if (id+i)%2 == 0 {
					port = "2526"
				}
				Register("def", "127.0.0.1", port, "u@example.com", "secret")
				_, _ = Get("def")
			}
		}(g)
	}
	wg.Wait()
}

func TestSendPlainAndHTML(t *testing.T) {
	srv := startMockSMTPServer(t, false)
	host, port := srv.hostPort(t)
	m := New(host, port, "sender@example.com", "secret-pass")

	if err := m.Send("alice@example.com; bob@example.com; ", "Hello\r\nWorld", "plain body text"); err != nil {
		t.Fatalf("Send plain error: %v", err)
	}

	htmlBody := "<html><body><div>Reset code: 123456</div></body></html>"
	if err := m.Send("alice@example.com", "Reset <now>", htmlBody); err != nil {
		t.Fatalf("Send html error: %v", err)
	}

	msgs := srv.captured()
	if len(msgs) != 2 {
		t.Fatalf("captured %d messages, want 2", len(msgs))
	}

	plain := msgs[0]
	if plain.auth != "\x00sender@example.com\x00secret-pass" {
		t.Fatalf("unexpected auth payload: %q", plain.auth)
	}
	if plain.from != "<sender@example.com>" {
		t.Fatalf("plain from = %q, want <sender@example.com>", plain.from)
	}
	if len(plain.rcpt) != 2 || plain.rcpt[0] != "<alice@example.com>" || plain.rcpt[1] != "<bob@example.com>" {
		t.Fatalf("plain rcpt = %v, want [alice bob]", plain.rcpt)
	}
	if !strings.Contains(plain.data, "Subject: HelloWorld\r\n") {
		t.Fatalf("expected CRLF stripped from subject, got:\n%s", plain.data)
	}
	if !strings.Contains(plain.data, "Content-Type: text/plain; charset=UTF-8\r\n") {
		t.Fatalf("expected text/plain header, got:\n%s", plain.data)
	}

	hm := msgs[1]
	if !strings.Contains(hm.data, "Content-Type: text/html; charset=UTF-8\r\n") {
		t.Fatalf("expected text/html header, got:\n%s", hm.data)
	}
	if !strings.Contains(hm.data, "<title>Reset &lt;now&gt;</title>") {
		t.Fatalf("expected escaped HTML title, got:\n%s", hm.data)
	}
	if !strings.Contains(hm.data, "<div>Reset code: 123456</div>") {
		t.Fatalf("expected HTML body content, got:\n%s", hm.data)
	}
}

func TestSendValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		mailer  *Mailer
		to      string
		wantErr error
	}{
		{
			name:    "nil mailer",
			mailer:  nil,
			to:      "a@example.com",
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "missing host",
			mailer:  New("", "25", "u@example.com", "p"),
			to:      "a@example.com",
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "missing port",
			mailer:  New("127.0.0.1", "", "u@example.com", "p"),
			to:      "a@example.com",
			wantErr: ErrInvalidConfig,
		},
		{
			name:    "empty recipients",
			mailer:  New("127.0.0.1", "25", "u@example.com", "p"),
			to:      " ; ; ",
			wantErr: ErrEmptyRecipients,
		},
		{
			name:    "crlf in recipient",
			mailer:  New("127.0.0.1", "25", "u@example.com", "p"),
			to:      "a@example.com\r\nBcc: evil@example.com",
			wantErr: ErrInvalidHeader,
		},
		{
			name:    "crlf in sender",
			mailer:  New("127.0.0.1", "25", "u@example.com\r\nX-Bad: 1", "p"),
			to:      "a@example.com",
			wantErr: ErrInvalidHeader,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.mailer.Send(tc.to, "subj", "body")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Send err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestSendTimeout(t *testing.T) {
	srv := startMockSMTPServer(t, true)
	host, port := srv.hostPort(t)
	m := New(host, port, "sender@example.com", "secret-pass")
	m.Timeout = 100 * time.Millisecond

	start := time.Now()
	err := m.Send("alice@example.com", "Timeout test", "body")
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected timeout error from hanging SMTP server")
	}
	var netErr net.Error
	if !errors.As(err, &netErr) || !netErr.Timeout() {
		t.Fatalf("expected net timeout error, got: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
}
