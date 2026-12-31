package main

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"net/mail"
	"net/netip"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Message struct {
	Name, Email, Service, Message string
}

type Sender interface {
	Send(context.Context, Message) error
}

func (c *contactHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	view := publicPages[r.URL.Path]
	text := view.T
	sent := view.Contact() + "?sent=1"
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, text("Please send your message using the contact form.", "Pour m’écrire, utilisez le formulaire de contact."), http.StatusMethodNotAllowed)
		return
	}
	if !sameSiteForm(r) {
		c.note("origin")
		http.Error(w, text("Please open the contact page on my site and send your message from there.", "Pour m’écrire, ouvrez la page de contact de mon site et envoyez votre message depuis cette page."), http.StatusForbidden)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" {
		c.note("content_type")
		http.Error(w, text("Please use the contact form to send your message.", "Merci d’utiliser le formulaire de contact pour m’écrire."), http.StatusUnsupportedMediaType)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		c.note("malformed")
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, text("There’s too much data to send. Please shorten your message and try again.", "Le contenu est trop volumineux. Raccourcissez votre message et réessayez."), http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, text("I couldn’t read the form. Please check your entries and try again.", "Le formulaire est illisible. Vérifiez les informations saisies et réessayez."), http.StatusBadRequest)
		}
		return
	}
	for _, entries := range r.PostForm {
		if len(entries) != 1 {
			c.note("duplicate_field")
			http.Error(w, text("A field was sent twice. Please return to the form and try again.", "Un champ a été envoyé en double. Revenez au formulaire et réessayez."), http.StatusBadRequest)
			return
		}
	}
	if r.PostForm.Get("website") != "" {
		c.note("honeypot")
		http.Redirect(w, r, sent, http.StatusSeeOther)
		return
	}
	msg, problems := validateContact(r.PostForm, text)
	retry := func(status int, detail string) {
		if detail != "" {
			problems["form"] = detail
		}
		view.Values, view.Errors, view.FormToken = msg, problems, c.issueToken()
		render(w, status, view)
	}
	refresh := text(
		"I’ve refreshed the form. Please check your message below and send it again.",
		"Le formulaire a été actualisé. Vérifiez votre message ci-dessous et envoyez-le à nouveau.")
	token, valid := c.verifyToken(r.PostForm.Get("form_token"))
	if !valid || !r.PostForm.Has("website") {
		c.note("incomplete_or_expired")
		retry(http.StatusUnprocessableEntity, refresh)
		return
	}
	if len(problems) > 0 {
		c.note("validation")
		retry(http.StatusUnprocessableEntity, "")
		return
	}
	if c.sender == nil {
		c.note("unconfigured")
		retry(http.StatusServiceUnavailable, text(
			"Email isn’t set up yet, so your message hasn’t been sent. It’s still in the form below. Please save a copy and try again later.",
			"L’envoi d’e-mails n’est pas encore configuré. Votre message n’est pas parti, mais il est toujours dans le formulaire ci-dessous. Gardez-en une copie et réessayez plus tard."))
		return
	}

	attempt := newAttempt(token, msg)
	status, reason := c.reserve(c.clientIP(r), &attempt)
	c.note(reason)
	switch status {
	case http.StatusUnprocessableEntity:
		retry(status, refresh)
		return
	case http.StatusConflict:
		retry(status, text(
			"A previous submission is still being sent. Please wait for confirmation before trying again.",
			"Un envoi précédent est toujours en cours. Attendez la confirmation avant de réessayer."))
		return
	case http.StatusTooManyRequests:
		w.Header().Set("Retry-After", "600")
		retry(status, text(
			"The form has reached its sending limit. Please keep a copy of your message and try again in ten minutes.",
			"Le formulaire a atteint sa limite d’envoi. Gardez une copie de votre message et réessayez dans dix minutes."))
		return
	case http.StatusSeeOther:
		http.Redirect(w, r, sent, http.StatusSeeOther)
		return
	}

	err = c.sender.Send(r.Context(), msg)
	c.finish(attempt, err == nil)
	if err != nil {
		c.note("delivery_failed")
		retry(http.StatusServiceUnavailable, text(
			"Something went wrong while sending your message. Your text is still below. Please save a copy and try again later.",
			"L’envoi a échoué. Votre texte est toujours dans le formulaire ci-dessous. Gardez-en une copie et réessayez plus tard."))
		return
	}
	http.Redirect(w, r, sent, http.StatusSeeOther)
}

func sameSiteForm(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
	default:
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		origin = r.Referer()
	}
	if origin == "" {
		return true // Clients without browser metadata are still rate limited.
	}
	u, err := url.Parse(origin)
	return err == nil && u.User == nil && strings.EqualFold(u.Host, r.Host) &&
		(u.Scheme == "https" || (u.Scheme == "http" && r.TLS == nil))
}

func validateContact(f url.Values, text func(en, fr string) string) (Message, map[string]string) {
	m := Message{
		Name:    strings.TrimSpace(f.Get("name")),
		Email:   strings.TrimSpace(f.Get("email")),
		Service: f.Get("service"),
		Message: strings.TrimSpace(strings.ReplaceAll(f.Get("message"), "\r\n", "\n")),
	}
	problems := make(map[string]string)
	if m.Name == "" || !utf8.ValidString(m.Name) || utf8.RuneCountInString(m.Name) > 100 ||
		strings.IndexFunc(f.Get("name"), unicode.IsControl) >= 0 {
		problems["name"] = text("Enter your name on one line, up to 100 characters.", "Saisissez votre nom sur une ligne, en 100 caractères maximum.")
	}
	if !plainAddress(m.Email) || strings.ContainsAny(f.Get("email"), "\r\n") {
		problems["email"] = text("Enter a valid email address.", "Saisissez une adresse e-mail valide.")
	}
	switch m.Service {
	case "general", "web", "api", "automation", "infrastructure", "consulting":
	default:
		problems["service"] = text("Choose a topic for your message.", "Choisissez un sujet pour votre message.")
	}
	if m.Message == "" || !utf8.ValidString(m.Message) || utf8.RuneCountInString(m.Message) > 4096 ||
		strings.IndexFunc(m.Message, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) >= 0 {
		problems["message"] = text("Enter a message of up to 4,096 characters.", "Écrivez un message de 4 096 caractères maximum.")
	}
	return m, problems
}

func plainAddress(s string) bool {
	if len(s) > 254 || strings.IndexFunc(s, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && a.Name == ""
}

func (c *contactHandler) clientIP(r *http.Request) netip.Addr {
	peer, _ := netip.ParseAddrPort(r.RemoteAddr)
	ip := peer.Addr().Unmap()
	if c.proxy.Contains(ip) {
		// One trusted proxy appends the verified peer. Ignore the client-supplied prefix.
		if lines := r.Header.Values("X-Forwarded-For"); len(lines) > 0 {
			line := lines[len(lines)-1]
			if forwarded, err := netip.ParseAddr(strings.TrimSpace(line[strings.LastIndexByte(line, ',')+1:])); err == nil {
				ip = forwarded.Unmap()
			}
		}
	}
	return ip
}
