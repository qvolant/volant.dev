package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"os"
	"strings"
	"time"
)

type smtpSender struct {
	host, port, tlsServerName, from, to, username, password string
}

func senderFromEnv() (Sender, error) {
	s := smtpSender{
		host:          os.Getenv("SMTP_HOST"),
		port:          os.Getenv("SMTP_PORT"),
		tlsServerName: os.Getenv("SMTP_TLS_SERVER_NAME"),
		from:          os.Getenv("SMTP_FROM"),
		to:            os.Getenv("SMTP_TO"),
		username:      os.Getenv("SMTP_USERNAME"),
		password:      os.Getenv("SMTP_PASSWORD"),
	}
	if s == (smtpSender{}) {
		return nil, nil
	}
	if s.host == "" || strings.ContainsAny(s.host, " /\\\t\r\n@") ||
		(strings.Contains(s.host, ":") && net.ParseIP(s.host) == nil) {
		return nil, errors.New("SMTP_HOST must be a hostname or IP address without a port")
	}
	if s.tlsServerName != "" && (strings.ContainsAny(s.tlsServerName, " /\\\t\r\n@") ||
		(strings.Contains(s.tlsServerName, ":") && net.ParseIP(s.tlsServerName) == nil)) {
		return nil, errors.New("SMTP_TLS_SERVER_NAME must be a hostname or IP address without a port")
	}
	if s.port != "587" && s.port != "465" {
		return nil, errors.New("SMTP_PORT must be 587 (STARTTLS) or 465 (implicit TLS)")
	}
	if !plainAddress(s.from) || !plainAddress(s.to) {
		return nil, errors.New("SMTP_FROM and SMTP_TO must each be a single email address")
	}
	if (s.username == "") != (s.password == "") {
		return nil, errors.New("SMTP_USERNAME and SMTP_PASSWORD must be configured together")
	}
	return &s, nil
}

func (s *smtpSender) serverName() string {
	if s.tlsServerName != "" {
		return s.tlsServerName
	}
	return s.host
}

func (s *smtpSender) tlsConfig() *tls.Config {
	return &tls.Config{ServerName: s.serverName(), MinVersion: tls.VersionTLS12}
}

func (s *smtpSender) Send(ctx context.Context, msg Message) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(s.host, s.port))
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}

	return s.sendOverConn(conn, s.tlsConfig(), msg)
}

func (s *smtpSender) sendOverConn(conn net.Conn, cfg *tls.Config, msg Message) error {
	// Never negotiate credentials or submit mail on an unencrypted connection.
	stream := conn
	if s.port == "465" {
		stream = tls.Client(conn, cfg)
	}
	client, err := smtp.NewClient(stream, s.serverName())
	if err != nil {
		return err
	}
	defer client.Close()
	if s.port == "587" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("SMTP server does not advertise STARTTLS")
		}
		if err := client.StartTLS(cfg); err != nil {
			return err
		}
	}
	if s.username != "" {
		if err := client.Auth(smtp.PlainAuth("", s.username, s.password, s.serverName())); err != nil {
			return err
		}
	}
	if err := client.Mail(s.from); err != nil {
		return err
	}
	if err := client.Rcpt(s.to); err != nil {
		return err
	}
	data, err := client.Data()
	if err != nil {
		return err
	}
	// The visitor's validated address is only a reply target, never an envelope address.
	_, err = fmt.Fprintf(data, "From: %s\r\nTo: %s\r\nReply-To: %s\r\nDate: %s\r\n"+
		"Subject: New contact from volant.dev\r\nMIME-Version: 1.0\r\n"+
		"Content-Type: text/plain; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n",
		s.from, s.to, msg.Email, time.Now().Format(time.RFC1123Z))
	if err != nil {
		return err
	}
	body := quotedprintable.NewWriter(data)
	if _, err := fmt.Fprintf(body, "From: %s\nService: %s\n\n%s\n", msg.Name, msg.Service, msg.Message); err != nil {
		return err
	}
	if err := body.Close(); err != nil {
		return err
	}
	// DATA acceptance is final. A failed QUIT must not trigger a retry.
	if err := data.Close(); err != nil {
		return err
	}
	_ = client.Quit()
	return nil
}
