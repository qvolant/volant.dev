package main

import (
	"strconv"
	"strings"
)

// Explicit language URLs never consult request headers. On a neutral URL,
// prefer the highest supported quality, breaking ties in browser order.
func preferredLanguage(header string) string {
	type choice struct {
		name    string
		quality float64
		order   int
	}
	weights := map[string]choice{}
	for i, item := range strings.Split(strings.ToLower(header), ",") {
		tag, param, hasParam := strings.Cut(strings.TrimSpace(item), ";")
		lang, _, _ := strings.Cut(strings.TrimSpace(tag), "-")
		if lang != "en" && lang != "fr" && lang != "*" {
			continue
		}
		q := 1.0
		if hasParam {
			key, value, ok := strings.Cut(param, "=")
			if !ok || strings.TrimSpace(key) != "q" {
				continue
			}
			value = strings.TrimSpace(value)
			if strings.Trim(value, "0123456789.") != "" {
				continue
			}
			var err error
			q, err = strconv.ParseFloat(value, 64)
			if err != nil || q < 0 || q > 1 {
				continue
			}
		}
		if prev, exists := weights[lang]; !exists || q > prev.quality {
			weights[lang] = choice{lang, q, i}
		}
	}
	best := choice{name: "en"}
	for _, lang := range []string{"en", "fr"} {
		entry, exists := weights[lang]
		if !exists {
			entry = weights["*"]
		}
		if entry.quality > best.quality || (entry.quality == best.quality && entry.order < best.order) {
			best = entry
			best.name = lang
		}
	}
	return best.name
}

type route struct {
	Neutral, English, French                       string
	enTitle, frTitle, enDescription, frDescription string
}

var routes = []route{
	{"/", "/en", "/fr", "Quentin Volant | Senior Software Engineer · Backend", "Quentin Volant | Ingénieur logiciel senior · Backend",
		"I’m Quentin Volant, a Senior Software Engineer in France. I specialize in backend engineering and particularly enjoy the DevOps side of building web applications.",
		"Je suis Quentin Volant, ingénieur logiciel senior en France. Ma spécialité, c’est le développement backend, avec un intérêt particulier pour le DevOps."},
	{"/skills", "/en/skills", "/fr/competences", "Backend Engineering, APIs & Deployment | Quentin Volant", "Développement backend, API et déploiement | Quentin Volant",
		"How I design web applications, connect services through APIs and work with teams to test, deploy and monitor software in production.",
		"Comment je conçois des applications web, relie des services par API et travaille avec les équipes pour tester, déployer et superviser les applications."},
	{"/work", "/en/work", "/fr/projets", "My Work | Quentin Volant", "Mes projets | Quentin Volant",
		"A selection of personal and professional projects that showcase my approach to software development.",
		"Une sélection de projets personnels et professionnels qui illustrent mon approche du développement logiciel."},
	{"/resume", "/en/resume", "/fr/parcours", "Quentin Volant | Senior Software Engineer Résumé", "CV de Quentin Volant | Ingénieur logiciel senior",
		"My work as a software engineer, from building websites for local shops to leading technical changes at Akena Technologies and working at Silvr and Hucency.",
		"Mon parcours de développeur, de mes premières missions en indépendant à mon poste chez Hucency, en passant par Akena Technologies et Silvr."},
	{"/contact", "/en/contact", "/fr/contact", "Contact Quentin Volant | Software Engineering", "Contacter Quentin Volant | Développement logiciel",
		"Have a question about a backend project, an API or a role on your engineering team? Send me a few lines about what you’re working on.",
		"Un projet d’application web, une question sur une API ou un poste à me proposer ? Écrivez-moi pour m’en parler. Quelques lignes suffisent pour commencer."},
	{"/privacy", "/en/privacy", "/fr/confidentialite", "Privacy | Quentin Volant", "Confidentialité | Quentin Volant",
		"How I count page views on volant.dev with Matomo, what stays private and how to opt out in this browser.",
		"Comment je compte les pages vues sur volant.dev avec Matomo, quelles données restent privées et comment désactiver le comptage dans ce navigateur."},
}

type page struct {
	route
	Lang          string
	Values        Message
	Errors        map[string]string
	FormToken     string
	Sent          bool
	CountPageview bool
	PrivacySignal bool
}

func (p page) FR() bool { return p.Lang == "fr" }
func (p page) T(en, fr string) string {
	if p.FR() {
		return fr
	}
	return en
}
func (p page) Path() string        { return p.T(p.English, p.French) }
func (p page) Title() string       { return p.T(p.enTitle, p.frTitle) }
func (p page) Description() string { return p.T(p.enDescription, p.frDescription) }
func (p page) Home() string        { return p.T("/en", "/fr") }
func (p page) Skills() string      { return p.T("/en/skills", "/fr/competences") }
func (p page) Work() string        { return p.T("/en/work", "/fr/projets") }
func (p page) Resume() string      { return p.T("/en/resume", "/fr/parcours") }
func (p page) Contact() string     { return p.T("/en/contact", "/fr/contact") }
func (p page) Privacy() string     { return p.T("/en/privacy", "/fr/confidentialite") }
