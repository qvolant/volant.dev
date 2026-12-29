package main

import (
	"bytes"
	"embed"
	"html/template"
	"io/fs"
	"net/http"
	"os"
	"strings"
)

// Embedding named files keeps private drafts and legacy downloads out of the binary.
//
//go:embed static/site.css static/site.js static/pageview.js static/img/portrait-relief.webp
//go:embed favicon.ico static/img/volant-v.svg static/img/volant-v-16.png static/img/volant-v-32.png static/img/volant-v-180.png
//go:embed static/fonts/manrope.woff2 static/fonts/caveat.woff2 static/fonts/Manrope-OFL.txt static/fonts/Caveat-OFL.txt
var public embed.FS

//go:embed templates/*.html
var views embed.FS

var layout = template.Must(template.ParseFS(views, "templates/*.html"))

func render(w http.ResponseWriter, status int, p page) {
	var body bytes.Buffer
	if err := layout.ExecuteTemplate(&body, "layout", p); err != nil {
		http.Error(w, "This page could not be displayed.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if p.CountPageview {
		w.Header().Set("Content-Security-Policy", w.Header().Get("Content-Security-Policy")+"; connect-src https://anna.volant.dev/matomo.php")
	}
	w.WriteHeader(status)
	_, _ = w.Write(body.Bytes())
}

func renderContact(w http.ResponseWriter, r *http.Request, status int, values Message, problems map[string]string) {
	p := publicPages[r.URL.Path]
	p.Values, p.Errors = values, problems
	render(w, status, p)
}

var publicPages = func() map[string]page {
	out := make(map[string]page)
	for _, route := range routes {
		out[route.English] = page{route: route, Lang: "en"}
		out[route.French] = page{route: route, Lang: "fr"}
	}
	return out
}()

func privacySignal(h http.Header) bool {
	for _, name := range []string{"DNT", "Sec-GPC"} {
		for _, line := range h.Values(name) {
			for _, value := range strings.Split(line, ",") {
				if strings.TrimSpace(value) == "1" {
					return true
				}
			}
		}
	}
	return false
}

func eligiblePageview(r *http.Request, p page) bool {
	// In production the TLS-terminating proxy overwrites X-Forwarded-Proto.
	proto := r.Header.Values("X-Forwarded-Proto")
	https := r.TLS != nil || (len(proto) == 1 && proto[0] == "https")
	if !https || r.Host != "volant.dev" || r.Method != http.MethodGet ||
		r.URL.EscapedPath() != p.Path() || p.PrivacySignal {
		return false
	}
	switch p.Neutral {
	case "/", "/skills", "/work", "/resume":
		return true
	case "/contact":
		return !r.URL.ForceQuery && r.URL.RawQuery == ""
	}
	return false
}

func newServer(sender Sender) http.Handler {
	measure := os.Getenv("VOLANT_MATOMO") == "production"
	mux := http.NewServeMux()
	for path, p := range publicPages {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			view := p
			if measure || path == p.Privacy() || path == p.Contact() {
				w.Header().Set("Cache-Control", "no-store")
			}
			view.PrivacySignal = privacySignal(r.Header)
			view.CountPageview = measure && eligiblePageview(r, view)
			if path == p.Contact() {
				view.Sent = r.URL.Query().Get("sent") == "1"
				if view.Sent {
					w.Header().Set("X-Robots-Tag", "noindex")
				}
			}
			render(w, http.StatusOK, view)
		})
		mux.Handle("GET "+path+"/{$}", http.RedirectHandler(path, http.StatusMovedPermanently))
	}
	for _, route := range routes {
		pattern := "GET " + route.Neutral
		if route.Neutral == "/" {
			pattern += "{$}"
		}
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Vary", "Accept-Language")
			p := page{route: route, Lang: preferredLanguage(strings.Join(r.Header.Values("Accept-Language"), ","))}
			http.Redirect(w, r, p.Path(), http.StatusFound)
		})
	}
	contact := newContact(sender)
	mux.Handle("POST /en/contact", contact)
	mux.Handle("POST /fr/contact", contact)
	mux.HandleFunc("POST /contact", func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = "/" + preferredLanguage(r.Header.Get("Accept-Language")) + "/contact"
		contact.ServeHTTP(w, r)
	})
	for from, to := range map[string]string{
		"/index.html": "/", "/skills.html": "/skills", "/resume.html": "/resume",
		"/contact.html": "/contact", "/confirm.html": "/contact",
		"/skills/": "/skills", "/work/": "/work", "/resume/": "/resume", "/contact/": "/contact",
		"/privacy/": "/privacy",
	} {
		if strings.HasSuffix(from, "/") {
			from += "{$}"
		}
		mux.Handle("GET "+from, http.RedirectHandler(to, http.StatusMovedPermanently))
	}
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("User-agent: *\nAllow: /\nSitemap: https://volant.dev/sitemap.xml\n"))
	})
	mux.HandleFunc("GET /sitemap.xml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.Write([]byte(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`))
		for _, route := range routes {
			for _, path := range []string{route.English, route.French} {
				w.Write([]byte("<url><loc>https://volant.dev" + path + "</loc></url>"))
			}
		}
		w.Write([]byte("</urlset>"))
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if info, err := fs.Stat(public, name); err == nil && info.Mode().IsRegular() {
			if name == "favicon.ico" {
				w.Header().Set("Content-Type", "image/x-icon")
			}
			w.Header().Set("Cache-Control", "public, max-age=3600")
			http.ServeFileFS(w, r, public, name)
			return
		}
		w.Header().Set("X-Robots-Tag", "noindex")
		p := page{Lang: "en", route: route{enTitle: "Page not found — Quentin Volant", frTitle: "Page introuvable — Quentin Volant"}}
		if strings.HasPrefix(r.URL.Path, "/fr/") {
			p.Lang = "fr"
		}
		render(w, http.StatusNotFound, p)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; font-src 'self'; img-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")

		mux.ServeHTTP(w, r)
	})
}
