/**
 * Trigger a browser download for `blob` under `filename`, revoking the object
 * URL after a 1-second grace window so async download delegates across engines
 * can latch the bytes cleanly.
 */
export function triggerBlobDownload(blob: Blob, filename: string): void {
  const url = URL.createObjectURL(blob)
  try {
    const a = document.createElement('a')
    a.href = url
    a.download = filename
    a.rel = 'noopener'
    document.body.appendChild(a)
    a.click()
    a.remove()
  }
  finally {
    // Revoke after the browser has had a chance to start the download.
    // 1s is conservative — most browsers latch the bytes synchronously
    // on `click()`, but `setTimeout` here keeps us safe across engines.
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
}
