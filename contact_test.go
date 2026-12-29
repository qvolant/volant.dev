package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type testSender func(context.Context, Message) error

func (send testSender) Send(ctx context.Context, m Message) error { return send(ctx, m) }

func contactFields() url.Values {
	return url.Values{
		"name": {"Zoë & Jo"}, "email": {"jo+site@example.org"}, "service": {"api"},
		"message": {"A <project> & its API"}, "website": {""},
	}
}

func contactRequest(body string) *http.Request {
	return contactRequestAt("/en/contact", body)
}

func contactRequestAt(path, body string) *http.Request {
	r := httptest.NewRequest("POST", "https://volant.dev"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Origin", "https://volant.dev")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	return r
}

func submitContact(server http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	server.ServeHTTP(w, r)
	return w
}

func checkContactResponse(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Errorf("expected %d, got %d", status, w.Code)
	}
	if status == 303 && w.Header().Get("Location") != "/en/contact?sent=1" {
		t.Errorf("unexpected redirect %q", w.Header().Get("Location"))
	}
	if status == 503 || status == 422 {
		body := w.Body.String()
		if !strings.Contains(body, "Zoë &amp; Jo") || !strings.Contains(body, "A &lt;project&gt; &amp; its API") {
			t.Error("form should retain escaped name and message for retry")
		}
		if !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Error("responses with personal details must not be stored")
		}
	}
}

func TestContactRejectsInvalidSubmissions(t *testing.T) {
	server := newServer(testSender(func(context.Context, Message) error {
		t.Error("unexpected delivery")
		return nil
	}))
	valid := contactFields().Encode()
	bot := contactFields()
	bot.Set("website", "spam")
	for _, tt := range []struct {
		name, body, header, value string
		status                    int
	}{
		{"duplicate field", valid + "&name=Other", "", "", 400},
		{"bad encoding", "name=%ZZ", "", "", 400},
		{"oversized", "message=" + strings.Repeat("a", 65536), "", "", 413},
		{"unsupported type", valid, "Content-Type", "text/plain", 415},
		{"foreign origin", valid, "Origin", "https://other.example", 403},
		{"foreign fetch", valid, "Sec-Fetch-Site", "cross-site", 403},
		{"honeypot", bot.Encode(), "", "", 303},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := contactRequest(tt.body)
			if tt.header != "" {
				r.Header.Set(tt.header, tt.value)
			}
			checkContactResponse(t, submitContact(server, r), tt.status)
		})
	}
	for _, tt := range []struct{ field, invalid string }{
		{"name", "  "}, {"email", "jo@example.org\r\nCc: more@example.org"},
		{"email", "not-an-email"}, {"service", "unknown"}, {"message", "  "},
		{"message", strings.Repeat("a", 4097)},
	} {
		form := contactFields()
		form.Set(tt.field, tt.invalid)
		w := submitContact(server, contactRequest(form.Encode()))
		if tt.field == "service" {
			checkContactResponse(t, w, 422)
		} else if w.Code != 422 {
			t.Errorf("invalid %s: expected 422, got %d", tt.field, w.Code)
		}
	}
}

func TestContactCanRetryAfterFailure(t *testing.T) {
	body := contactFields().Encode()
	checkContactResponse(t, submitContact(newServer(nil), contactRequest(body)), 503)
	var calls int
	server := newServer(testSender(func(_ context.Context, m Message) error {
		calls++
		if m != (Message{Name: "Zoë & Jo", Email: "jo+site@example.org", Service: "api", Message: "A <project> & its API"}) {
			t.Errorf("unexpected message %+v", m)
		}
		if calls == 1 {
			return errors.New("private transport diagnostic")
		}
		return nil
	}))
	w := submitContact(server, contactRequest(body))
	checkContactResponse(t, w, 503)
	if strings.Contains(w.Body.String(), "private transport diagnostic") {
		t.Error("transport diagnostic exposed")
	}
	checkContactResponse(t, submitContact(server, contactRequest(body)), 303)
	// A duplicate from an old form must resolve to the same English confirmation.
	checkContactResponse(t, submitContact(server, contactRequestAt("/contact", body)), 303)
	if calls != 2 {
		t.Errorf("expected a retry after failure, got %d calls", calls)
	}
}

func TestFrenchContact(t *testing.T) {
	var calls int
	server := newServer(testSender(func(context.Context, Message) error { calls++; return nil }))
	post := func(fields url.Values) *httptest.ResponseRecorder {
		r := contactRequestAt("/fr/contact", fields.Encode())
		r.Header.Set("Accept-Language", "en")
		return submitContact(server, r)
	}
	bad := contactFields()
	bad.Set("email", "invalide")
	w := post(bad)
	checkContactResponse(t, w, 422)
	if !strings.Contains(w.Body.String(), "adresse e-mail valide") || !strings.Contains(w.Body.String(), `action="/fr/contact"`) {
		t.Error("validation and retry must stay in French")
	}
	w = post(contactFields())
	if calls != 1 || w.Code != 303 || w.Header().Get("Location") != "/fr/contact?sent=1" {
		t.Errorf("expected a single delivery and French confirmation, got %d calls, %d to %q", calls, w.Code, w.Header().Get("Location"))
	}
}

func TestContactDeduplicatesPendingAndDelivered(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	server := newServer(testSender(func(context.Context, Message) error {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return nil
	}))
	post := func() *httptest.ResponseRecorder {
		return submitContact(server, contactRequest(contactFields().Encode()))
	}
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- post() }()
	select {
	case <-started:
	case w := <-first:
		t.Fatalf("first request returned %d without sending", w.Code)
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("delivery did not start")
	}
	second := make(chan *httptest.ResponseRecorder, 1)
	go func() { second <- post() }()
	select {
	case w := <-second:
		checkContactResponse(t, w, 409)
	case <-time.After(3 * time.Second):
		t.Error("duplicate blocked on original delivery")
	}
	close(release)
	checkContactResponse(t, <-first, 303)
	checkContactResponse(t, post(), 303)
	if calls.Load() != 1 {
		t.Errorf("expected one delivery, got %d", calls.Load())
	}
}

func TestContactRateLimitUsesTrustedPeer(t *testing.T) {
	t.Setenv("TRUSTED_PROXY_CIDR", "192.0.2.0/24")
	for _, peer := range []string{"192.0.2.1:1234", "203.0.113.1:1234"} {
		t.Run(peer, func(t *testing.T) {
			server := newServer(testSender(func(context.Context, Message) error { return nil }))
			for i := 1; i <= 7; i++ {
				form := contactFields()
				form.Set("message", fmt.Sprintf("Project %d", i))
				r := contactRequest(form.Encode())
				r.RemoteAddr = peer
				client := "198.51.100.1"
				if i == 7 {
					client = "198.51.100.2"
				}
				r.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d, %s", i+2, client))
				want := 303
				if i == 6 || (i == 7 && peer == "203.0.113.1:1234") {
					want = 429
				}
				checkContactResponse(t, submitContact(server, r), want)
			}
		})
	}
}

func TestSMTPConfiguration(t *testing.T) {
	for _, key := range []string{"HOST", "PORT", "TLS_SERVER_NAME", "FROM", "TO", "USERNAME", "PASSWORD"} {
		t.Setenv("SMTP_"+key, "")
	}
	if sender, err := senderFromEnv(); sender != nil || err != nil {
		t.Fatal("empty SMTP settings should disable delivery")
	}
	t.Setenv("SMTP_HOST", "smtp.example.org")
	t.Setenv("SMTP_PORT", "587")
	t.Setenv("SMTP_FROM", "site@example.org")
	t.Setenv("SMTP_TO", "owner@example.org")
	t.Setenv("SMTP_USERNAME", "site")
	t.Setenv("SMTP_PASSWORD", "test-only")
	if sender, err := senderFromEnv(); sender == nil || err != nil {
		t.Fatalf("complete SMTP settings rejected: %v", err)
	}
	for key, bad := range map[string]string{
		"SMTP_PORT": "25", "SMTP_PASSWORD": "", "SMTP_FROM": "", "SMTP_TLS_SERVER_NAME": "bad.example:465",
		"SMTP_TO": "owner@example.org\r\nCc: other@example.org",
	} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, bad)
			if sender, err := senderFromEnv(); sender != nil || err == nil {
				t.Error("unsafe or incomplete SMTP settings accepted")
			}
		})
	}
}
