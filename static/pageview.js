// This script only receives a server-selected, localized page path.
async function countPageview(path) {
  try {
    if (location.origin !== 'https://volant.dev' || location.pathname !== path ||
        window.top !== window || navigator.webdriver || document.prerendering ||
        document.visibilityState === 'prerender' || pageviewPreference() !== 'allowed') return

    await fetch('https://anna.volant.dev/matomo.php', {
      method: 'POST',
      mode: 'cors',
      credentials: 'omit',
      referrerPolicy: 'no-referrer',
      redirect: 'error',
      body: new URLSearchParams({
        idsite: '1',
        rec: '1',
        apiv: '1',
        send_image: '0',
        url: 'https://volant.dev' + path
      })
    })
  } catch {
    // Blocked or unavailable measurement must never affect the page.
  }
}

countPageview(document.currentScript.dataset.matomoPage)
