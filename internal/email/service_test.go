package email

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
)

func TestEmailHeaderInjectionAndStrictSTARTTLS(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				_, _ = fmt.Fprint(c, "220 mock-smtp ESMTP\r\n")
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					line := sc.Text()
					upper := strings.ToUpper(line)
					switch {
					case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
						_, _ = fmt.Fprint(c, "250-mock-smtp\r\n250 SIZE 10240000\r\n")
					case strings.HasPrefix(upper, "QUIT"):
						_, _ = fmt.Fprint(c, "221 Bye\r\n")
						return
					default:
						_, _ = fmt.Fprint(c, "250 OK\r\n")
					}
				}
			}(conn)
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	var port int
	_, _ = fmt.Sscanf(portStr, "%d", &port)

	svc := &Service{}

	// 1. tls_mode=starttls должен отклонять сервер без STARTTLS вместо тихого plaintext
	err = svc.sendWithSettings(context.Background(), &Settings{
		Host:        host,
		Port:        port,
		FromAddress: "noreply@example.org",
		TLSMode:     "starttls",
	}, "user@example.org", "Test", "Hello")
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("expected STARTTLS unsupported error, got %v", err)
	}

	// 2. Адреса с CR/LF должны отклоняться до SMTP-команд
	err = svc.sendWithSettings(context.Background(), &Settings{
		Host:        host,
		Port:        port,
		FromAddress: "noreply@example.org",
		TLSMode:     "none",
	}, "user@example.org\r\nRCPT TO:<evil@example.org>", "Test", "Hello")
	if err == nil || !strings.Contains(err.Error(), "управляющие символы") {
		t.Fatalf("expected control char rejection in recipient, got %v", err)
	}

	if got := sanitizeHeaderValue("Alert\r\nBcc: evil@example.org"); strings.ContainsAny(got, "\r\n\x00") {
		t.Fatalf("expected sanitized header without CR/LF/NUL, got %q", got)
	}
}
