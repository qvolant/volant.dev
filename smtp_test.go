package main

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSMTPInternalTLSIdentity(t *testing.T) {
	// httptest's certificate is valid for example.com.
	fixture := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer fixture.Close()
	certificate := fixture.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(fixture.Certificate())
	const expectedName = "example.com"
	if err := fixture.Certificate().VerifyHostname(expectedName); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{expectedName, "wrong.invalid"} {
		t.Run(name, func(t *testing.T) {
			s := smtpSender{host: "srv-captain--stalwart", port: "465", tlsServerName: name,
				username: "test", password: "dummy", from: "sender@example.com", to: "recipient@example.com"}
			cfg := s.tlsConfig()
			cfg.RootCAs = roots
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			done := make(chan struct {
				auth bool
				err  error
			}, 1)
			go func() {
				var auth bool
				err := func() error {
					raw, err := listener.Accept()
					if err != nil {
						return err
					}
					defer raw.Close()
					_ = raw.SetDeadline(time.Now().Add(4 * time.Second))
					conn := tls.Server(raw, &tls.Config{Certificates: []tls.Certificate{certificate}, MinVersion: tls.VersionTLS12})
					if err := conn.Handshake(); err != nil {
						return err
					}
					if _, err := fmt.Fprint(conn, "220 test ESMTP\r\n"); err != nil {
						return err
					}
					r := bufio.NewReader(conn)
					for {
						line, err := r.ReadString('\n')
						if err != nil {
							return err
						}
						switch {
						case strings.HasPrefix(line, "EHLO "):
							_, err = fmt.Fprint(conn, "250-test\r\n250 AUTH PLAIN\r\n")
						case strings.HasPrefix(line, "AUTH PLAIN "):
							auth = true
							_, err = fmt.Fprint(conn, "235 authenticated\r\n")
						case strings.HasPrefix(line, "MAIL FROM:") || strings.HasPrefix(line, "RCPT TO:"):
							_, err = fmt.Fprint(conn, "250 OK\r\n")
						case line == "DATA\r\n":
							if _, err = fmt.Fprint(conn, "354 end with dot\r\n"); err != nil {
								return err
							}
							for {
								line, err = r.ReadString('\n')
								if err != nil {
									return err
								}
								if line == ".\r\n" {
									break
								}
							}
							_, err = fmt.Fprint(conn, "250 accepted\r\n")
						case line == "QUIT\r\n":
							_, err = fmt.Fprint(conn, "221 bye\r\n")
							return err
						default:
							return fmt.Errorf("unexpected SMTP command")
						}
						if err != nil {
							return err
						}
					}
				}()
				done <- struct {
					auth bool
					err  error
				}{auth, err}
			}()
			conn, err := net.Dial("tcp", listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
			err = s.sendOverConn(conn, cfg, Message{Email: "visitor@example.com", Name: "Test", Service: "Test", Message: "Test"})
			_ = conn.Close()
			got := <-done
			if name == expectedName {
				if err != nil || got.err != nil || !got.auth {
					t.Fatalf("valid TLS identity failed: client=%v server=%v auth=%t", err, got.err, got.auth)
				}
			} else if err == nil || got.auth {
				t.Fatalf("wrong certificate identity must fail before credentials: err=%v auth=%t", err, got.auth)
			}
		})
	}
}

func TestSMTPNameFallback(t *testing.T) {
	s := smtpSender{host: "box.example.com"}
	if s.serverName() != s.host || s.tlsConfig().ServerName != s.host {
		t.Fatal("default identity must remain SMTP_HOST")
	}
	s.tlsServerName = "mail.example.com"
	if s.serverName() != "mail.example.com" || s.tlsConfig().ServerName != "mail.example.com" {
		t.Fatal("explicit identity was not used")
	}
}
