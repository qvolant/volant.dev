package main

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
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

func renderedFormToken(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	fields := regexp.MustCompile(`<input\b[^>]*\bname="form_token"[^>]*>`).FindAllString(w.Body.String(), -1)
	if len(fields) != 1 || !strings.Contains(fields[0], `type="hidden"`) || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("expected one hidden token on an uncached contact form")
	}
	match := regexp.MustCompile(`value="([^"]+)"`).FindStringSubmatch(fields[0])
	if match == nil {
		t.Fatal("empty form token")
	}
	return html.UnescapeString(match[1])
}

func contactForm(t *testing.T, server http.Handler, path string) url.Values {
	t.Helper()
	w := submitContact(server, httptest.NewRequest("GET", "https://volant.dev"+path, nil))
	checkContactResponse(t, w, 200)
	form := contactFields()
	form.Set("form_token", renderedFormToken(t, w))
	return form
}

func TestContactFormRecovery(t *testing.T) {
	for _, reason := range []string{"missing", "tampered", "expired", "restarted", "missing website"} {
		t.Run(reason, func(t *testing.T) {
			now := time.Unix(1_800_000_000, 0)
			clock := func() time.Time { return now }
			calls := 0
			sender := testSender(func(context.Context, Message) error { calls++; return nil })
			server := newServerWithClock(sender, clock)
			form := contactForm(t, server, "/en/contact")
			initial := form.Get("form_token")
			switch reason {
			case "missing":
				form.Del("form_token")
			case "tampered":
				i := len(initial) / 2
				form.Set("form_token", initial[:i]+string(initial[i]^1)+initial[i+1:])
			case "expired":
				now = now.Add(2 * time.Hour)
			case "restarted":
				server = newServerWithClock(sender, clock)
			case "missing website":
				form.Del("website")
			}
			w := submitContact(server, contactRequest(form.Encode()))
			next := checkContactResponse(t, w, 422)
			body := html.UnescapeString(w.Body.String())
			if calls != 0 || next == initial || !strings.Contains(body, form.Get("email")) || !strings.Contains(body, `value="api" selected`) {
				t.Fatal("expected a fresh form retaining email and topic without sending")
			}
			form.Set("website", "")
			form.Set("form_token", next)
			form.Set("message", "Could we discuss the project at https://example.org/project?")
			checkContactResponse(t, submitContact(server, contactRequest(form.Encode())), 303)
			if calls != 1 {
				t.Error("immediate retry with a link should reach the sender")
			}
		})
	}
}

func checkContactResponse(t *testing.T, w *httptest.ResponseRecorder, status int) string {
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
	}
	if status == 429 || status == 409 || status == 503 || status == 422 {
		return renderedFormToken(t, w)
	}
	return ""
}

func TestContactRejectsInvalidSubmissions(t *testing.T) {
	server := newServer(testSender(func(context.Context, Message) error {
		t.Error("unexpected delivery")
		return nil
	}))
	valid := contactForm(t, server, "/en/contact").Encode()
	bot := contactForm(t, server, "/en/contact")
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
		form := contactForm(t, server, "/en/contact")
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
	disabled := newServer(nil)
	checkContactResponse(t, submitContact(disabled, contactRequest(contactForm(t, disabled, "/en/contact").Encode())), 503)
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
	form := contactForm(t, server, "/en/contact")
	w := submitContact(server, contactRequest(form.Encode()))
	next := checkContactResponse(t, w, 503)
	if strings.Contains(w.Body.String(), "private transport diagnostic") {
		t.Error("transport diagnostic exposed")
	}
	form.Set("form_token", next)
	body := form.Encode()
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
	bad := contactForm(t, server, "/fr/contact")
	bad.Set("email", "invalide")
	w := post(bad)
	next := checkContactResponse(t, w, 422)
	if !strings.Contains(w.Body.String(), "adresse e-mail valide") || !strings.Contains(w.Body.String(), `action="/fr/contact"`) {
		t.Error("validation and retry must stay in French")
	}
	form := contactFields()
	form.Set("form_token", next)
	w = post(form)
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
	form := contactForm(t, server, "/en/contact")
	body := form.Encode()
	post := func() *httptest.ResponseRecorder {
		return submitContact(server, contactRequest(body))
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
	for _, email := range []string{form.Get("email"), "other@example.org"} {
		form.Set("email", email)
		req := contactRequest(form.Encode())
		second := make(chan *httptest.ResponseRecorder, 1)
		go func() { second <- submitContact(server, req) }()
		select {
		case w := <-second:
			checkContactResponse(t, w, 409)
		case <-time.After(3 * time.Second):
			t.Error("duplicate blocked on original delivery")
		}
	}
	close(release)
	checkContactResponse(t, <-first, 303)
	checkContactResponse(t, post(), 303)
	// A second browser tab has a different token but the same message.
	other := contactForm(t, server, "/en/contact")
	checkContactResponse(t, submitContact(server, contactRequest(other.Encode())), 303)
	if calls.Load() != 1 {
		t.Errorf("expected one delivery, got %d", calls.Load())
	}
}

func TestContactSpentTokenOutlivesDuplicateWindow(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	calls := 0
	server := newServerWithClock(testSender(func(context.Context, Message) error {
		calls++
		return nil
	}), func() time.Time { return now })
	form := contactForm(t, server, "/fr/contact")
	post := func() *httptest.ResponseRecorder {
		r := contactRequestAt("/contact", form.Encode())
		r.Header.Set("Accept-Language", "fr-CA")
		return submitContact(server, r)
	}
	for _, elapsed := range []time.Duration{0, 2*time.Hour - time.Second} {
		now = now.Add(elapsed)
		w := post()
		if w.Code != 303 || w.Header().Get("Location") != "/fr/contact?sent=1" || calls != 1 {
			t.Fatalf("after %v: expected French confirmation and one delivery, got %d and %d deliveries", elapsed, w.Code, calls)
		}
	}
	form.Set("email", "other@example.org")
	checkContactResponse(t, post(), 422)
	if calls != 1 {
		t.Error("spent token allowed a different payload")
	}
}

func TestContactRateLimitUsesTrustedPeer(t *testing.T) {
	for _, tt := range []struct {
		cidr, peer string
		trusted    bool
	}{
		{"192.0.2.0/24", "192.0.2.1:1234", true},
		{"192.0.2.0/24", "203.0.113.1:1234", false},
		{"0.0.0.0/0", "192.0.2.1:1234", false},
		{"::/0", "[2001:db8::1]:1234", false},
	} {
		t.Run(tt.cidr+" "+tt.peer, func(t *testing.T) {
			t.Setenv("TRUSTED_PROXY_CIDR", tt.cidr)
			server := newServer(testSender(func(context.Context, Message) error { return nil }))
			for i := 1; i <= 7; i++ {
				form := contactForm(t, server, "/en/contact")
				form.Set("message", fmt.Sprintf("Project %d", i))
				r := contactRequest(form.Encode())
				r.RemoteAddr = tt.peer
				client := "198.51.100.1"
				if i == 7 {
					client = "198.51.100.2"
				}
				r.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d, %s", i+2, client))
				want := 303
				if i == 6 || (i == 7 && !tt.trusted) {
					want = 429
				}
				checkContactResponse(t, submitContact(server, r), want)
			}
		})
	}
}

func TestContactCampaign(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	calls := 0
	server := newServerWithClock(testSender(func(context.Context, Message) error {
		calls++
		if calls == 1 {
			return errors.New("temporary failure")
		}
		return nil
	}), func() time.Time { return now })
	post := func(i int, message string) *httptest.ResponseRecorder {
		t.Helper()
		form := contactForm(t, server, "/en/contact")
		form.Set("email", fmt.Sprintf("user%d@example.org", i))
		form.Set("message", message)
		r := contactRequest(form.Encode())
		r.RemoteAddr = fmt.Sprintf("192.0.2.%d:5555", i)
		return submitContact(server, r)
	}
	long := strings.Repeat("é", 78) + " x"
	if w := post(1, long); w.Code != 503 {
		t.Fatalf("expected transport failure, got %d", w.Code)
	}
	// Failed deliveries must not consume one of the two campaign slots.
	checkContactResponse(t, post(2, long), 303)
	checkContactResponse(t, post(3, long), 303)
	variant := strings.Repeat("É", 78) + "  \n X"
	w := post(4, variant)
	checkContactResponse(t, w, 429)
	if calls != 3 || !strings.Contains(w.Body.String(), variant) || w.Header().Get("Retry-After") == "" {
		t.Error("campaign should retain the unsent message and provide retry guidance")
	}
	for i := 5; i <= 7; i++ {
		checkContactResponse(t, post(i, strings.Repeat("é", 79)), 303)
	}
	now = now.Add(10 * time.Minute)
	checkContactResponse(t, post(4, variant), 303)
	if calls != 7 {
		t.Errorf("expected short messages and expired campaign to pass, got %d attempts", calls)
	}
}

func TestContactGlobalLimit(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	calls := 0
	server := newServerWithClock(testSender(func(context.Context, Message) error {
		calls++
		return nil
	}), func() time.Time { return now })
	for i := 1; i <= 31; i++ {
		form := contactForm(t, server, "/en/contact")
		form.Set("message", fmt.Sprintf("Project %d", i))
		r := contactRequest(form.Encode())
		r.RemoteAddr = fmt.Sprintf("192.0.2.%d:5555", i)
		w := submitContact(server, r)
		if i <= 30 {
			checkContactResponse(t, w, 303)
			continue
		}
		next := checkContactResponse(t, w, 429)
		if calls != 30 || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), form.Get("message")) {
			t.Fatal("expected global refusal with preserved message and retry guidance")
		}
		now = now.Add(10 * time.Minute)
		form.Set("form_token", next)
		checkContactResponse(t, submitContact(server, contactRequest(form.Encode())), 303)
		if calls != 31 {
			t.Error("retry after global reset did not reach sender")
		}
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
