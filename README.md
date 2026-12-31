# volant.dev

Bilingual portfolio served by one Go process. The server embeds the templates, fonts, portrait and a small set of public files. It needs no database, JavaScript build or third-party packages.

## Local development

Use Go 1.24 or newer. From the project root run

```sh
go test -count=1 ./...
go vet ./...
go run .
```

Open [the local site](http://127.0.0.1:8080/). The default listener is loopback only. Override it with `LISTEN_ADDR`. Restart after editing embedded files. To check concurrent contact requests, run `go test -race ./...` on a Go toolchain with cgo and a C compiler.

## Public surface

| Neutral path | English | Français |
| --- | --- | --- |
| / | /en | /fr |
| /skills | /en/skills | /fr/competences |
| /work | /en/work | /fr/projets |
| /resume | /en/resume | /fr/parcours |
| /contact | /en/contact | /fr/contact |
| /privacy | /en/privacy | /fr/confidentialite |

Neutral requests return temporary, uncached redirects based on the browser’s weighted `Accept-Language` header. English is the fallback. The EN/FR links go straight to equivalent pages and all navigation stays in that language, without cookies. Legacy .html links redirect to neutral paths. The old confirmation URL leads to Contact. The sitemap contains only the twelve localized pages.

The asset list in `server.go` is explicit. Never serve the checkout as a static directory. The old portfolio, project images and CV download are withheld. Review their contents and obtain the owner's approval before making any public. Manrope and Caveat are served locally with their SIL Open Font Licenses in `static/fonts`.

## Production page counts

Leave `VOLANT_MATOMO` unset for development, previews and tests. Only the exact value `production` enables the feature at server startup. To disable it, unset the variable and restart. Before enabling it, verify that Matomo site 1 still masks IP addresses and enforces cookieless measurement. The production reverse proxy must preserve the original Host, overwrite `X-Forwarded-Proto` with the actual protocol and prevent direct access to the application port.

Only HTTPS GET requests to the exact host `volant.dev` and canonical localized About, Skills, My Work, Résumé and Contact paths can load the local pageview script. Contact requests with any query, form submissions, confirmations, Privacy, redirects, errors and static assets are excluded. The server honors Do Not Track and Global Privacy Control and prevents caching of personalized HTML. Only eligible responses allow a connection to the Matomo endpoint.

The browser sends at most one credentialless POST to `https://anna.volant.dev/matomo.php` with fixed tracking parameters for site 1 and the canonical localized URL. It excludes query strings, fragments, referrers, titles, identifiers and form data. The Go server never sends analytics. Framed pages, prerenders, WebDriver, browser privacy signals, an existing Matomo opt-out cookie and unreadable preferences all suppress the request.

Use the Privacy footer link to opt out or reverse that choice. The browser stores only an explicit refusal in `localStorage` under `volant.pageviews.disabled`. If that write fails, the control tries `sessionStorage` for the current tab and reports whether the choice was saved. No preference data is written on an ordinary visit. The control works independently of the measurement script.

Never send test requests to the live endpoint. Use local Go handler tests and intercept all browser network requests before simulating the production origin. Return local fixtures or block requests, including any requests to Matomo.

## Contact delivery

Use the host's runtime secret storage. Never put credentials in the repository, Docker build arguments or browser. Leave **all** SMTP variables unset for a local preview. The form then validates requests and returns HTTP 503 with the submitted fields intact. Automated tests use an in-memory fake sender.

| Environment variable | Purpose |
| --- | --- |
| SMTP_HOST | Mail server TCP address (hostname or IP, without port) |
| SMTP_TLS_SERVER_NAME | Optional certificate hostname; defaults to SMTP_HOST |
| SMTP_PORT | 587 for required STARTTLS or 465 for implicit TLS |
| SMTP_FROM | Fixed, verified sender address |
| SMTP_TO | Fixed recipient address |
| SMTP_USERNAME, SMTP_PASSWORD | Optional pair for SMTP PLAIN over TLS |
| TRUSTED_PROXY_CIDR | Optional network of a trusted direct reverse proxy |

For mail on the same CapRover overlay, use the internal service DNS name as SMTP_HOST (for example srv-captain--stalwart), port 465, and the certificate DNS name as SMTP_TLS_SERVER_NAME (for example mail.volant.dev). TLS verification and SMTP authentication use that same expected certificate identity. If the mail server is external and its hostname matches the certificate, leave the override unset. No host files, static IPs, or TLS exceptions are needed.

The visitor address is used as Reply-To. The site does not store messages or log their contents. Email is delivered through the configured provider, whose mailbox and retention rules apply. Requests are limited to 64 KiB.

The form needs no JavaScript or cookies. A signed token expires after two hours or a server restart. If it expires, the visitor can review the preserved fields and submit the refreshed form. A successful submission binds the token to that message until expiry. Other forms suppress exact repeats for ten minutes. Pending repeats cannot start a second send.

Fixed ten-minute windows allow five SMTP attempts per client and thirty overall, with eight concurrent sends. Failed attempts count but can be retried. For identical messages of at least 80 characters after lowercasing and collapsing whitespace, only two distinct trimmed, lowercased email addresses are accepted per window. Submissions under two seconds count only as a signal. Logs report aggregate counts on traffic at ten-minute intervals, without addresses, message text or tokens. Bounded in-memory fingerprints and limits reset on restart. Use a single replica because each process has its own signing key and quotas.

By default the socket peer determines the quota. Behind a proxy this may put every visitor in the same bucket. Before setting `TRUSTED_PROXY_CIDR`, verify the direct peer and confirm it overwrites or appends the verified client address as the rightmost X-Forwarded-For value. Use the narrowest verified range, preferably a single peer (`/32` or `/128`). Never assume a Docker subnet is trusted. Missing, invalid and `/0` prefixes disable forwarding trust. Preserve the original Host and terminate HTTPS at the proxy.

## Docker and CapRover

Build and exercise an isolated local preview with no SMTP credentials.

```sh
docker build -t volant-dev:local-redesign .
docker run --rm --name volant-dev-local-redesign -p 127.0.0.1:8080:8080 --read-only --cap-drop=ALL --security-opt=no-new-privileges volant-dev:local-redesign
```

The build runs the tests and vet before compiling a static binary. The runtime contains the binary and CA roots, runs as UID 65532 and listens on container port 8080. Check `GET /healthz` for liveness and verify the language redirects, both contact pages and the withheld URLs. Health does not imply SMTP readiness.

Releases to https://volant.dev are manual. A push to GitHub does not deploy the site. Package the approved commit with `git -c core.autocrlf=false archive --format=tar -o ../volant.tar <commit>`. Check the archive contents, then upload it through the CapRover Deployment tab. The root `captain-definition` selects the Dockerfile.

Use one instance with Container HTTP Port set to `8080`. Keep SMTP settings in the app's runtime environment. Record the previous image and port before each release. After deployment, check that `/healthz` returns the text `ok` and that the English and French pages work over HTTPS. If a rollback is needed, restore both the previous image and its port.
