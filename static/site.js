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
