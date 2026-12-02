// Tests the copy-prompt delegated click handler (site/assets/js/copy-prompt.js)
// bundled with its shared clipboardCore.ts fallback in a DOM with deterministic timers.

import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { resolve } from 'node:path'
import { describe, expect, it } from 'bun:test'

// jsdom is a dependency of the frontend, as for site-media.test.mjs.
const require = createRequire(new URL('../../../frontend/package.json', import.meta.url))
const { JSDOM } = require('jsdom')

const SCRIPT = resolve(import.meta.dirname, 'copy-prompt.js')
const VIRTUAL_CLIPBOARD_CORE = resolve(import.meta.dirname, 'lib/clipboard-core.ts')
const CLIPBOARD_CORE_SOURCE = readFileSync(
  resolve(import.meta.dirname, '../../../frontend/src/lib/clipboardCore.ts'),
  'utf8',
)

let cachedBundlePromise

/** The script as Hugo bundles it: copy-prompt.js plus the mounted clipboardCore.ts helper. */
function bundledScript() {
  cachedBundlePromise ??= (async () => {
    const result = await Bun.build({
      entrypoints: [SCRIPT],
      format: 'iife',
      files: {
        [VIRTUAL_CLIPBOARD_CORE]: CLIPBOARD_CORE_SOURCE,
      },
    })
    if (!result.success)
      throw new AggregateError(result.logs, 'copy-prompt.js does not bundle')
    return result.outputs[0].text()
  })()
  return cachedBundlePromise
}

async function flushMicrotasks() {
  for (let i = 0; i < 6; i++)
    await Promise.resolve()
}

/**
 * Build a JSDOM page wired with copy-prompt.js and a deterministic timer queue
 * so tests can assert clipboard writes, textarea fallbacks, focus restoration,
 * and 1800ms label resets without sleeping.
 */
async function createCopyPromptFixture({
  bodyHtml,
  clipboard = undefined,
  execCommand = undefined,
}) {
  const dom = new JSDOM(`<!doctype html><html><body>${bodyHtml}</body></html>`, {
    runScripts: 'outside-only',
    pretendToBeVisual: true,
  })
  const { window } = dom
  const { document } = window

  const timers = new Map()
  const clearedTimers = []
  let nextTimerId = 1
  window.setTimeout = (fn, delay) => {
    const id = nextTimerId++
    timers.set(id, { fn, delay })
    return id
  }
  window.clearTimeout = (id) => {
    clearedTimers.push(id)
    timers.delete(id)
  }

  Object.defineProperty(window.navigator, 'clipboard', {
    configurable: true,
    value: clipboard,
  })
  if (execCommand !== undefined) {
    Object.defineProperty(document, 'execCommand', {
      configurable: true,
      writable: true,
      value: execCommand,
    })
  }
  else {
    delete document.execCommand
  }

  const bundle = await bundledScript()
  window.eval(bundle)

  const runTimers = () => {
    const snapshot = Array.from(timers.entries())
    timers.clear()
    for (const [, entry] of snapshot)
      entry.fn()
  }

  return {
    window,
    document,
    timers,
    clearedTimers,
    runTimers,
    evalAgain: () => window.eval(bundle),
    close: () => window.close(),
  }
}

describe('copy-prompt.js', () => {
  it('copies via Clipboard API on button and nested child clicks, respects data-copied-label, and resets after 1800ms', async () => {
    const copiedTexts = []
    const fx = await createCopyPromptFixture({
      bodyHtml: `
        <div class="copy-prompt" id="custom-card">
          <button type="button" class="copy-prompt-btn" data-copied-label="Prompt copied!">Copy prompt</button>
          <div class="copy-prompt-body"><pre><code>leapmux --custom</code></pre></div>
        </div>
        <div class="copy-prompt" id="default-card">
          <button type="button" class="copy-prompt-btn"><span class="btn-label">Copy</span></button>
          <div class="copy-prompt-body"><pre><code>leapmux --default</code></pre></div>
        </div>
      `,
      clipboard: {
        writeText: (text) => {
          copiedTexts.push(text)
          return Promise.resolve()
        },
      },
    })
    try {
      // 1. Direct button click with custom data-copied-label.
      const customBtn = fx.document.querySelector('#custom-card .copy-prompt-btn')
      customBtn.click()
      await flushMicrotasks()

      expect(copiedTexts).toEqual(['leapmux --custom'])
      expect(customBtn.textContent).toBe('Prompt copied!')
      expect(customBtn.classList.contains('is-copied')).toBe(true)
      expect(fx.timers.size).toBe(1)
      expect(Array.from(fx.timers.values())[0].delay).toBe(1800)

      fx.runTimers()
      expect(customBtn.textContent).toBe('Copy prompt')
      expect(customBtn.classList.contains('is-copied')).toBe(false)
      expect(fx.timers.size).toBe(0)

      // 2. Click on nested <span> inside button with default "Copied" label.
      const defaultBtn = fx.document.querySelector('#default-card .copy-prompt-btn')
      const nestedSpan = defaultBtn.querySelector('.btn-label')
      nestedSpan.click()
      await flushMicrotasks()

      expect(copiedTexts).toEqual(['leapmux --custom', 'leapmux --default'])
      expect(defaultBtn.textContent).toBe('Copied')
      expect(defaultBtn.classList.contains('is-copied')).toBe(true)
      expect(fx.timers.size).toBe(1)
      expect(Array.from(fx.timers.values())[0].delay).toBe(1800)

      fx.runTimers()
      expect(defaultBtn.textContent).toBe('Copy')
      expect(defaultBtn.classList.contains('is-copied')).toBe(false)
    }
    finally {
      fx.close()
    }
  })

  it('cancels the previous timer and preserves the original label on rapid repeat clicks', async () => {
    const fx = await createCopyPromptFixture({
      bodyHtml: `
        <div class="copy-prompt">
          <button type="button" class="copy-prompt-btn" data-copied-label="Copied!">Copy command</button>
          <div class="copy-prompt-body"><pre><code>leapmux doctor</code></pre></div>
        </div>
      `,
      clipboard: {
        writeText: () => Promise.resolve(),
      },
    })
    try {
      const btn = fx.document.querySelector('.copy-prompt-btn')

      btn.click()
      await flushMicrotasks()
      expect(btn.dataset.origLabel).toBe('Copy command')
      expect(btn.textContent).toBe('Copied!')
      expect(btn.classList.contains('is-copied')).toBe(true)
      expect(fx.timers.size).toBe(1)
      const firstTimerId = Array.from(fx.timers.keys())[0]

      // Second click before the first 1800ms timer expires.
      btn.click()
      await flushMicrotasks()
      expect(fx.clearedTimers).toContain(firstTimerId)
      expect(fx.timers.has(firstTimerId)).toBe(false)
      expect(fx.timers.size).toBe(1)
      expect(btn.dataset.origLabel).toBe('Copy command')
      expect(btn.textContent).toBe('Copied!')
      expect(btn.classList.contains('is-copied')).toBe(true)

      // Running the second timer restores the true original label.
      fx.runTimers()
      expect(btn.textContent).toBe('Copy command')
      expect(btn.classList.contains('is-copied')).toBe(false)
      expect(fx.timers.size).toBe(0)
    }
    finally {
      fx.close()
    }
  })

  it('falls back to a temporary textarea in document.body when clipboard is missing or writeText rejects', async () => {
    const promptText = 'curl -fsSL https://leapmux.dev/install.sh | sh'

    // 1. Missing navigator.clipboard.
    let capturedMissing = null
    const fxMissing = await createCopyPromptFixture({
      bodyHtml: `
        <button type="button" id="other-focus">Other</button>
        <div class="copy-prompt">
          <button type="button" class="copy-prompt-btn">Copy</button>
          <div class="copy-prompt-body"><pre><code>${promptText}</code></pre></div>
        </div>
      `,
      clipboard: undefined,
      execCommand(cmd) {
        const ta = this.querySelector('textarea')
        capturedMissing = {
          cmd,
          parent: ta?.parentNode ?? null,
          value: ta?.value ?? null,
          readOnly: ta?.readOnly ?? false,
        }
        return true
      },
    })
    try {
      const otherBtn = fxMissing.document.querySelector('#other-focus')
      const copyBtn = fxMissing.document.querySelector('.copy-prompt-btn')
      otherBtn.focus()
      expect(fxMissing.document.activeElement).toBe(otherBtn)

      copyBtn.click()
      expect(capturedMissing).toEqual({
        cmd: 'copy',
        parent: fxMissing.document.body,
        value: promptText,
        readOnly: true,
      })
      expect(fxMissing.document.querySelector('textarea')).toBeNull()
      expect(fxMissing.document.activeElement).toBe(copyBtn)
      expect(copyBtn.classList.contains('is-copied')).toBe(true)
      expect(copyBtn.textContent).toBe('Copied')

      fxMissing.runTimers()
      expect(copyBtn.classList.contains('is-copied')).toBe(false)
      expect(copyBtn.textContent).toBe('Copy')
    }
    finally {
      fxMissing.close()
    }

    // 2. navigator.clipboard.writeText rejects.
    let capturedRejected = null
    const fxRejected = await createCopyPromptFixture({
      bodyHtml: `
        <button type="button" id="other-focus">Other</button>
        <div class="copy-prompt">
          <button type="button" class="copy-prompt-btn" data-copied-label="Done">Copy</button>
          <div class="copy-prompt-body"><pre><code>${promptText}</code></pre></div>
        </div>
      `,
      clipboard: {
        writeText: () => Promise.reject(new Error('permission denied')),
      },
      execCommand(cmd) {
        const ta = this.querySelector('textarea')
        capturedRejected = {
          cmd,
          parent: ta?.parentNode ?? null,
          value: ta?.value ?? null,
        }
        return true
      },
    })
    try {
      const otherBtn = fxRejected.document.querySelector('#other-focus')
      const copyBtn = fxRejected.document.querySelector('.copy-prompt-btn')
      otherBtn.focus()

      copyBtn.click()
      await flushMicrotasks()

      expect(capturedRejected).toEqual({
        cmd: 'copy',
        parent: fxRejected.document.body,
        value: promptText,
      })
      expect(fxRejected.document.querySelector('textarea')).toBeNull()
      expect(fxRejected.document.activeElement).toBe(copyBtn)
      expect(copyBtn.classList.contains('is-copied')).toBe(true)
      expect(copyBtn.textContent).toBe('Done')

      fxRejected.runTimers()
      expect(copyBtn.textContent).toBe('Copy')
      expect(copyBtn.classList.contains('is-copied')).toBe(false)
    }
    finally {
      fxRejected.close()
    }
  })

  it('mounts the fallback textarea inside an open dialog and restores focus to the button', async () => {
    const promptText = 'leapmux daemon status'
    let captured = null
    const fx = await createCopyPromptFixture({
      bodyHtml: `
        <dialog open id="prompt-dialog">
          <button type="button" id="dialog-other">Other</button>
          <div class="copy-prompt">
            <button type="button" class="copy-prompt-btn">Copy</button>
            <div class="copy-prompt-body"><pre><code>${promptText}</code></pre></div>
          </div>
        </dialog>
      `,
      clipboard: undefined,
      execCommand(cmd) {
        const ta = this.querySelector('textarea')
        captured = {
          cmd,
          parent: ta?.parentNode ?? null,
          value: ta?.value ?? null,
        }
        return true
      },
    })
    try {
      const dialog = fx.document.querySelector('#prompt-dialog')
      const otherBtn = fx.document.querySelector('#dialog-other')
      const copyBtn = fx.document.querySelector('.copy-prompt-btn')
      otherBtn.focus()
      expect(fx.document.activeElement).toBe(otherBtn)

      copyBtn.click()
      expect(captured).toEqual({
        cmd: 'copy',
        parent: dialog,
        value: promptText,
      })
      expect(dialog.querySelector('textarea')).toBeNull()
      expect(fx.document.activeElement).toBe(copyBtn)
      expect(copyBtn.classList.contains('is-copied')).toBe(true)
      expect(copyBtn.textContent).toBe('Copied')

      fx.runTimers()
      expect(copyBtn.textContent).toBe('Copy')
      expect(copyBtn.classList.contains('is-copied')).toBe(false)
    }
    finally {
      fx.close()
    }
  })

  it('leaves the button unchanged and schedules no timer when fallback execCommand fails, throws, or is absent', async () => {
    const failureCases = [
      {
        label: 'returns false',
        execCommand: () => false,
      },
      {
        label: 'throws',
        execCommand: () => {
          throw new Error('execCommand blocked')
        },
      },
      { label: 'absent', execCommand: undefined },
    ]

    for (const scenario of failureCases) {
      const fx = await createCopyPromptFixture({
        bodyHtml: `
          <div class="copy-prompt">
            <button type="button" class="copy-prompt-btn">Copy</button>
            <div class="copy-prompt-body"><pre><code>leapmux --fail</code></pre></div>
          </div>
        `,
        clipboard: undefined,
        execCommand: scenario.execCommand,
      })
      try {
        const btn = fx.document.querySelector('.copy-prompt-btn')
        expect(() => btn.click(), scenario.label).not.toThrow()
        expect(btn.classList.contains('is-copied'), scenario.label).toBe(false)
        expect(btn.textContent, scenario.label).toBe('Copy')
        expect(fx.timers.size, scenario.label).toBe(0)
        expect(fx.document.querySelector('textarea'), scenario.label).toBeNull()
      }
      finally {
        fx.close()
      }
    }
  })

  it('ignores non-matching click targets and missing card structure while handling empty code elements', async () => {
    const copiedTexts = []
    const fx = await createCopyPromptFixture({
      bodyHtml: `
        <button type="button" id="unrelated-btn">Unrelated</button>
        <button type="button" class="copy-prompt-btn" id="orphan-btn">Orphan</button>
        <div class="copy-prompt" id="missing-code-card">
          <button type="button" class="copy-prompt-btn">No code</button>
          <div class="copy-prompt-body"><p>Plain text</p></div>
        </div>
        <div class="copy-prompt" id="empty-code-card">
          <button type="button" class="copy-prompt-btn">Copy empty</button>
          <div class="copy-prompt-body"><pre><code></code></pre></div>
        </div>
      `,
      clipboard: {
        writeText: (text) => {
          copiedTexts.push(text)
          return Promise.resolve()
        },
      },
    })
    try {
      // 1. Click outside any .copy-prompt-btn.
      fx.document.querySelector('#unrelated-btn').click()
      // 2. Click .copy-prompt-btn outside .copy-prompt.
      const orphanBtn = fx.document.querySelector('#orphan-btn')
      orphanBtn.click()
      // 3. Click .copy-prompt-btn inside .copy-prompt lacking .copy-prompt-body code.
      const missingCodeBtn = fx.document.querySelector('#missing-code-card .copy-prompt-btn')
      missingCodeBtn.click()
      // 4. Non-Element click targets lacking .closest (document and Text node).
      expect(() => fx.document.dispatchEvent(new fx.window.MouseEvent('click', { bubbles: true }))).not.toThrow()
      const textNode = fx.document.createTextNode('bare text')
      fx.document.body.appendChild(textNode)
      expect(() => textNode.dispatchEvent(new fx.window.MouseEvent('click', { bubbles: true }))).not.toThrow()

      await flushMicrotasks()
      expect(copiedTexts).toEqual([])
      expect(orphanBtn.classList.contains('is-copied')).toBe(false)
      expect(missingCodeBtn.classList.contains('is-copied')).toBe(false)
      expect(fx.timers.size).toBe(0)

      // 5. Empty <code></code> copies empty string cleanly without throwing.
      const emptyCodeBtn = fx.document.querySelector('#empty-code-card .copy-prompt-btn')
      emptyCodeBtn.click()
      await flushMicrotasks()
      expect(copiedTexts).toEqual([''])
      expect(emptyCodeBtn.classList.contains('is-copied')).toBe(true)
      expect(emptyCodeBtn.textContent).toBe('Copied')
      fx.runTimers()
      expect(emptyCodeBtn.textContent).toBe('Copy empty')
      expect(emptyCodeBtn.classList.contains('is-copied')).toBe(false)
    }
    finally {
      fx.close()
    }
  })

  it('attaches only one click listener across repeated evaluations via window.__lmCopyPromptWired', async () => {
    let writeCount = 0
    const fx = await createCopyPromptFixture({
      bodyHtml: `
        <div class="copy-prompt">
          <button type="button" class="copy-prompt-btn">Copy</button>
          <div class="copy-prompt-body"><pre><code>leapmux once</code></pre></div>
        </div>
      `,
      clipboard: {
        writeText: () => {
          writeCount++
          return Promise.resolve()
        },
      },
    })
    try {
      expect(fx.window.__lmCopyPromptWired).toBe(true)

      let clickListenersAdded = 0
      const originalAddEventListener = fx.document.addEventListener.bind(fx.document)
      fx.document.addEventListener = (type, listener, options) => {
        if (type === 'click')
          clickListenersAdded++
        return originalAddEventListener(type, listener, options)
      }

      fx.evalAgain()
      expect(clickListenersAdded).toBe(0)

      fx.document.querySelector('.copy-prompt-btn').click()
      await flushMicrotasks()
      expect(writeCount).toBe(1)
    }
    finally {
      fx.close()
    }
  })
})
