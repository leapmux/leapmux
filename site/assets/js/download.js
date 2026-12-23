// Shows what to do next after a visitor starts a direct download.
//
// A download link that points at a file carries data-lm-download-file. The
// browser stays on the page when the visitor follows it, so the page gives no
// sign that anything happened. This script then reveals the hint that the same
// download block holds: the file name, and the link to the next step.
(function () {
  if (window.__lmDownloadWired)
    return
  window.__lmDownloadWired = true

  document.addEventListener('click', (event) => {
    const link = event.target && event.target.closest ? event.target.closest('a[data-lm-download-file]') : null
    if (!link)
      return
    const block = link.closest('[data-lm-download]')
    const hint = block && block.querySelector('[data-lm-download-hint]')
    if (!hint)
      return
    const file = hint.querySelector('[data-lm-download-hint-file]')
    if (file)
      file.textContent = link.dataset.lmDownloadFile
    hint.hidden = false
  })
})()
