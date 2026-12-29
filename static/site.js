// The form and navigation work without JavaScript.
const form = document.querySelector('.contact form')
if (form) {
  const button = form.querySelector('button')
  const label = button.querySelector('span')
  const original = label.textContent
  const format = new Intl.NumberFormat(document.documentElement.lang)
  const message = form.elements.message
  const limit = document.querySelector('#limit')

  function updateCount() {
    limit.textContent = format.format(message.value.length) + ' / ' + format.format(message.maxLength)
  }

  message.addEventListener('input', updateCount)
  form.addEventListener('submit', () => {
    button.disabled = true
    label.textContent = button.dataset.pending
  })
  window.addEventListener('pageshow', () => {
    updateCount()
    button.disabled = false
    label.textContent = original
  })
}

// Only an explicit refusal is stored. The preference UI needs no tracking script.
const refusalKey = 'volant.pageviews.disabled'

function pageviewPreference() {
  try {
    const dnt = [navigator.doNotTrack, window.doNotTrack, navigator.msDoNotTrack]
    if (navigator.globalPrivacyControl || dnt.some(value => value === '1' || value === 'yes')) return 'signal'
    if (/(?:^|;\s*)mtm_consent_removed(?:=|;|$)/.test(document.cookie)) return 'legacy'
    if (localStorage.getItem(refusalKey) !== null) return 'disabled'
    return sessionStorage.getItem(refusalKey) === null ? 'allowed' : 'temporary'
  } catch {
    return 'unavailable'
  }
}

const toggle = document.querySelector('#pageview-toggle')
if (toggle) {
  const status = document.querySelector('#pageview-status')
  let state

  function refreshPreference() {
    state = status.hasAttribute('data-server-signal') ? 'signal' : pageviewPreference()
    status.textContent = status.dataset[state]
    toggle.hidden = !['allowed', 'disabled', 'temporary'].includes(state)
    toggle.textContent = state === 'allowed' ? toggle.dataset.refuse : toggle.dataset.restore
  }

  function refuse() {
    try {
      localStorage.setItem(refusalKey, '1')
      if (localStorage.getItem(refusalKey) !== null) return
    } catch {
      // Some browsers allow reads but reject writes when storage is full.
    }
    sessionStorage.setItem(refusalKey, '1')
  }

  toggle.addEventListener('click', () => {
    const previous = state
    try {
      if (state === 'allowed') {
        refuse()
      } else {
        if (state === 'disabled') localStorage.removeItem(refusalKey)
        if (sessionStorage.getItem(refusalKey) !== null) sessionStorage.removeItem(refusalKey)
      }
      refreshPreference()
      if (state === previous) status.textContent = status.dataset.failed
    } catch {
      status.textContent = status.dataset.failed
    }
  })
  window.addEventListener('storage', refreshPreference)
  window.addEventListener('pageshow', refreshPreference)
  refreshPreference()
}
