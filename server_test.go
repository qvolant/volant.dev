package main

import (
	"crypto/sha256"
	"encoding/xml"
	"fmt"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestPublicRoutes(t *testing.T) {
	server := newServer(nil)
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		server.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}

	for legacy, clean := range map[string]string{
		"/index.html": "/", "/skills.html": "/skills", "/resume.html": "/resume",
		"/contact.html": "/contact", "/confirm.html": "/contact",
	} {
		w := get(legacy)
		if w.Code != 301 || w.Header().Get("Location") != clean {
			t.Errorf("%s: expected 301 to %s, got %d to %q", legacy, clean, w.Code, w.Header().Get("Location"))
		}
	}
	for _, path := range []string{
		"/portfolio", "/portfolio.html", "/static/resume.pdf", "/static/img/portfolio/gs.png",
		"/static/", "/static/js/main.js", "/.git/config", "/go.mod", "/main.go", "/missing",
	} {
		if w := get(path); w.Code != 404 {
			t.Errorf("%s: must be unavailable, got %d", path, w.Code)
		}
	}

	// Pin the owner's selected portrait, including in the packaged server.
	const portrait = "6c6ee2804f1062128459143c8a485f03025e890a7422b4ca597e4b98ddcafccf"
	w := get("/static/img/portrait-relief.webp")
	if w.Code != 200 || fmt.Sprintf("%x", sha256.Sum256(w.Body.Bytes())) != portrait {
		t.Errorf("portrait missing or changed (status %d)", w.Code)
	}
}

func TestLanguageNegotiation(t *testing.T) {
	server := newServer(nil)
	for _, tt := range []struct{ path, languages, want string }{
		{"/", "", "/en"},
		{"/resume", "de, es", "/en/resume"},
		{"/skills", "fr-CA, en;q=0.8", "/fr/competences"},
		{"/work", "", "/en/work"},
		{"/work", "en;q=0.4, fr-CA", "/fr/projets"},
		{"/resume", "en-US;q=0.3, fr-FR;q=0.9", "/fr/parcours"},
		{"/contact", "de, fr-BE;q=0.8, en;q=0.7", "/fr/contact"},
		{"/skills", "fr;q=0.2, en;q=0.9", "/en/skills"},
		{"/", "fr;q=0, en-GB", "/en"},
	} {
		r := httptest.NewRequest("GET", tt.path, nil)
		if tt.languages != "" {
			r.Header.Set("Accept-Language", tt.languages)
		}
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		h := w.Header()
		if w.Code != 302 || h.Get("Location") != tt.want {
			t.Errorf("%s (%q): expected 302 to %s, got %d to %q", tt.path, tt.languages, tt.want, w.Code, h.Get("Location"))
		}
		if !strings.Contains(h.Get("Cache-Control"), "no-store") || !strings.EqualFold(h.Get("Vary"), "Accept-Language") || h.Get("Set-Cookie") != "" {
			t.Errorf("%s: expected uncached language selection without cookies", tt.path)
		}
	}
}

func TestLanguageAlternates(t *testing.T) {
	server := newServer(nil)
	var sitemap struct {
		URLs []string `xml:"url>loc"`
	}
	w := httptest.NewRecorder()
	server.ServeHTTP(w, httptest.NewRequest("GET", "/sitemap.xml", nil))
	if err := xml.Unmarshal(w.Body.Bytes(), &sitemap); err != nil {
		t.Fatal(err)
	}

	link := regexp.MustCompile(`<link\b[^>]*>`)
	anchor := regexp.MustCompile(`<a\b[^>]*\shref="([^"]*)"[^>]*>`)
	titles := make(map[string]string)
	for en, fr := range map[string]string{
		"/en": "/fr", "/en/skills": "/fr/competences", "/en/resume": "/fr/parcours", "/en/contact": "/fr/contact",
		"/en/work": "/fr/projets",
	} {
		pair := map[string]string{"en": en, "fr": fr}
		for lang, path := range pair {
			if !slices.Contains(sitemap.URLs, "https://volant.dev"+path) {
				t.Errorf("missing from sitemap: %s", path)
			}
			w := httptest.NewRecorder()
			r := httptest.NewRequest("GET", path, nil)
			r.Header.Set("Accept-Language", map[string]string{"fr": "en", "en": "fr"}[lang])
			server.ServeHTTP(w, r)
			body := w.Body.String()
			if w.Header().Get("Vary") != "" || w.Header().Get("Set-Cookie") != "" {
				t.Errorf("%s: explicit locale should not negotiate or set cookies", path)
			}
			if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || !strings.Contains(body, `<html lang="`+lang+`"`) {
				t.Errorf("%s: expected %s page, got status %d", path, lang, w.Code)
				continue
			}
			_, rest, _ := strings.Cut(body, "<title>")
			title, _, found := strings.Cut(rest, "</title>")
			if !found || strings.TrimSpace(title) == "" || titles[lang+title] != "" {
				t.Errorf("%s: missing title or same title as %s", path, titles[lang+title])
			}
			titles[lang+title] = path
			for _, match := range anchor.FindAllStringSubmatch(body, -1) {
				tag, href := match[0], match[1]
				u, err := url.Parse(href)
				if err != nil {
					t.Errorf("%s: invalid link %q: %v", path, href, err)
					continue
				}
				newTab := strings.Contains(tag, `target="_blank"`)
				if (u.Scheme == "http" || u.Scheme == "https") && !strings.EqualFold(u.Hostname(), "volant.dev") {
					if !newTab || !strings.Contains(tag, `rel="noopener noreferrer"`) {
						t.Errorf("%s: expected a protected new-tab link to %s", path, href)
					}
				} else if newTab {
					t.Errorf("%s: %s should not open a new tab", path, href)
				}
			}
			links := link.FindAllString(body, -1)
			for locale, target := range pair {
				if !slices.ContainsFunc(links, func(tag string) bool {
					return strings.Contains(tag, `rel="alternate"`) &&
						strings.Contains(tag, `hreflang="`+locale+`"`) &&
						strings.Contains(tag, `href="https://volant.dev`+target+`"`)
				}) {
					t.Errorf("%s: missing %s alternate to %s", path, locale, target)
				}
			}
		}
	}
}

func TestWorkNavigation(t *testing.T) {
	server := newServer(nil)
	get := func(path string) string {
		w := httptest.NewRecorder()
		server.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Body.String()
	}
	nav := regexp.MustCompile(`(?s)<nav\b[^>]*>.*?</nav>`)
	section := regexp.MustCompile(`(?s)<section\b[^>]*>.*?</section>`)
	subheading := regexp.MustCompile(`<h2\b[^>]*>\s*([^<]+)`)
	article := regexp.MustCompile(`(?s)<article\b[^>]*>.*?</article>`)
	anchor := regexp.MustCompile(`<a\b[^>]*href="https?://[^>]*>`)
	projects := []struct{ name, url string }{
		{"VTT Tools", "https://vtt.tools/"},
		{"PiQnic", "https://piqnic.net/"},
		{"LockPeek", "https://lockpeek.volant.dev/"},
		{"Pause", "https://pause.volant.dev/"},
		{"Silvr", "https://www.silvr.co/"},
		{"Hucency", "https://hucency.com/"},
		{"QueerView", "https://queerview.net/"},
	}
	type group struct {
		heading string
		count   int
	}
	for _, tt := range []struct {
		home, work, alternate, label string
		groups                       []group
	}{
		{"/en", "/en/work", "/fr/projets", "My Work", []group{{"Personal projects", 4}, {"In-house projects", 2}, {"Freelance projects", 1}}},
		{"/fr", "/fr/projets", "/en/work", "Mes projets", []group{{"Projets personnels", 4}, {"Projets en entreprise", 2}, {"Missions freelance", 1}}},
	} {
		link := regexp.MustCompile(`<a\b[^>]*href="` + tt.work + `"[^>]*>\s*` + tt.label + `\s*</a>`)
		if !link.MatchString(nav.FindString(get(tt.home))) {
			t.Errorf("%s: missing %q in main navigation", tt.home, tt.label)
		}
		body := get(tt.work)
		current := link.FindString(nav.FindString(body))
		if !strings.Contains(current, `aria-current="page"`) {
			t.Errorf("%s: %q must be the current menu item", tt.work, tt.label)
		}
		if !strings.Contains(body, `href="`+tt.alternate+`"`) {
			t.Errorf("%s: language switch must lead to %s", tt.work, tt.alternate)
		}
		canonical := regexp.MustCompile(`<link\b[^>]*rel="canonical"[^>]*>`).FindString(body)
		if !strings.Contains(canonical, `href="https://volant.dev`+tt.work+`"`) {
			t.Errorf("%s: missing localized canonical URL", tt.work)
		}
		heading := regexp.MustCompile(`<h1\b[^>]*>\s*` + tt.label + `\b`)
		if !heading.MatchString(body) {
			t.Errorf("%s: expected a %q heading", tt.work, tt.label)
		}
		var groups []group
		for _, block := range section.FindAllString(body, -1) {
			if cards := article.FindAllString(block, -1); len(cards) > 0 {
				beforeCards, _, _ := strings.Cut(block, "<article")
				title := ""
				if match := subheading.FindStringSubmatch(beforeCards); match != nil {
					title = strings.TrimSpace(match[1])
				}
				groups = append(groups, group{title, len(cards)})
			}
		}
		if !slices.Equal(groups, tt.groups) {
			t.Errorf("%s: got project sections %v, want %v", tt.work, groups, tt.groups)
		}
		cards := article.FindAllString(body, -1)
		if len(cards) != len(projects) {
			t.Errorf("%s: got %d project cards, want %d", tt.work, len(cards), len(projects))
		}
		for i, card := range cards[:min(len(cards), len(projects))] {
			project := projects[i]
			links := anchor.FindAllString(card, -1)
			if !strings.Contains(card, project.name) || len(links) == 0 {
				t.Errorf("%s: card %d should show %s and link to %s", tt.work, i+1, project.name, project.url)
			}
			for _, tag := range links {
				if !strings.Contains(tag, `href="`+project.url+`"`) {
					t.Errorf("%s: expected a link to %s, got %s", tt.work, project.url, tag)
				}
			}
		}
	}
}
