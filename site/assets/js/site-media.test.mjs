// Tests the clip control of the site (site/assets/js/site-media.js) in a DOM,
// with the playback of each <video> stubbed.

import { createRequire } from 'node:module'
import { resolve } from 'node:path'
import { describe, expect, it } from 'bun:test'

// jsdom is a dependency of the frontend, as for scripts/built-site.mjs.
const require = createRequire(new URL('../../../frontend/package.json', import.meta.url))
const { JSDOM } = require('jsdom')

const SCRIPT = resolve(import.meta.dirname, 'site-media.js')

/** The script as the site serves it: head-end.html bundles it with its import into one IIFE. */
async function bundledScript() {
  const result = await Bun.build({
    entrypoints: [SCRIPT],
    format: 'iife',
  })
  if (!result.success)
    throw new AggregateError(result.logs, 'site-media.js does not bundle')
  return result.outputs[0].text()
}

/**
 * Run the script on a page with one standalone clip of the light theme, where `play` settles as the stub says,
 * and return the <video> once the rejection of `play` settled.
 */
async function clipAfterPlay(play) {
  const dom = new JSDOM(`<!doctype html><html><body><figure class="doc-screenshot">
    <div class="lm-clip"><img class="lm-clip-poster" src="/images/docs/clip-poster-light.png" alt="">
    <video class="lm-managed-video" data-video-role="clip" data-theme-variant="light"
      data-video-src="/videos/docs/clip-light.mp4" data-video-src-2x="/videos/docs/clip-light-2x.mp4" width="1280" muted playsinline></video>
    </div></figure></body></html>`, { runScripts: 'outside-only', pretendToBeVisual: true })
  const { window } = dom
  window.matchMedia = () => ({
    matches: false,
    addEventListener() {},
  })
  window.HTMLMediaElement.prototype.load = () => {}
  window.HTMLMediaElement.prototype.pause = () => {}
  window.HTMLMediaElement.prototype.play = function () {
    return play(window)
  }
  window.eval(await bundledScript())
  // Let the rejection of play() reach its handler.
  await new Promise(resolveTick => setTimeout(resolveTick, 0))
  const video = window.document.querySelector('video')
  return {
    video,
    close: () => window.close(),
  }
}

describe('site-media.js', () => {
  it('gives the visitor the controls of a clip that the browser refuses to start by itself', async () => {
    const { video, close } = await clipAfterPlay(window => Promise.reject(new window.DOMException('autoplay refused', 'NotAllowedError')))
    try {
      expect(video.controls).toBe(true)
      expect(video.classList.contains('is-visible')).toBe(true)
      expect(video.getAttribute('poster')).toBe('/images/docs/clip-poster-light.png')
    }
    finally {
      close()
    }
  })

  it('changes nothing when a pause interrupts the start of a clip', async () => {
    const { video, close } = await clipAfterPlay(window => Promise.reject(new window.DOMException('interrupted', 'AbortError')))
    try {
      expect(video.controls).toBe(false)
      expect(video.classList.contains('is-visible')).toBe(false)
    }
    finally {
      close()
    }
  })
})

/**
 * Run the script on a page with two scenes, the first one active, where the poster of the second one waits in its data
 * attributes, as the home page renders it. `saveData` states the Save-Data choice of the visitor. Returns the poster
 * of the second scene once the page finished loading, and the tab that opens that scene.
 */
async function scenesAfterLoad(saveData) {
  const panel = (key, active) => `<div class="lm-scene-panel${active ? ' is-active' : ''}" id="lm-scene-panel-${key}" role="tabpanel">
      <figure class="doc-screenshot"><div class="lm-clip"><img class="lm-clip-poster" alt=""
        ${active
          ? `src="/images/${key}.webp"`
          : `data-lm-poster="/images/${key}.webp" data-lm-poster-set="/images/${key}.webp 1280w"`}>
      <video class="lm-managed-video" data-video-role="scene" data-theme-variant="light" data-video-src="/videos/${key}.mp4" width="1280" muted playsinline></video>
      </div></figure></div>`
  const dom = new JSDOM(`<!doctype html><html><body><section class="lm-scenes">
    <div role="tablist"><button role="tab" aria-controls="lm-scene-panel-first" aria-selected="true">First</button>
    <button role="tab" aria-controls="lm-scene-panel-second" aria-selected="false">Second</button></div>
    ${panel('first', true)}${panel('second', false)}</section></body></html>`, { runScripts: 'outside-only', pretendToBeVisual: true })
  const { window } = dom
  window.matchMedia = () => ({
    matches: false,
    addEventListener() {},
  })
  window.HTMLMediaElement.prototype.load = () => {}
  window.HTMLMediaElement.prototype.pause = () => {}
  window.HTMLMediaElement.prototype.play = () => Promise.resolve()
  if (saveData !== undefined) {
    Object.defineProperty(window.navigator, 'connection', {
      value: { saveData },
    })
  }
  window.eval(await bundledScript())
  window.dispatchEvent(new window.Event('load'))
  const document = window.document
  return {
    poster: document.querySelector('#lm-scene-panel-second img'),
    tab: document.querySelector('[aria-controls="lm-scene-panel-second"]'),
    close: () => window.close(),
  }
}

describe('site-media.js scene posters', () => {
  it('fetches the posters of the other scenes once the page finished loading', async () => {
    for (const saveData of [undefined, false]) {
      const { poster, close } = await scenesAfterLoad(saveData)
      try {
        expect(poster.getAttribute('src'), String(saveData)).toBe('/images/second.webp')
        expect(poster.hasAttribute('data-lm-poster'), String(saveData)).toBe(false)
      }
      finally {
        close()
      }
    }
  })

  // The other posters weigh about 0.45 MB at 2x, which a visitor who saves data may never see.
  it('fetches a poster only when its scene opens, for a visitor who asks to save data', async () => {
    const { poster, tab, close } = await scenesAfterLoad(true)
    try {
      expect(poster.hasAttribute('src')).toBe(false)
      expect(poster.getAttribute('data-lm-poster')).toBe('/images/second.webp')
      tab.click()
      expect(poster.getAttribute('src')).toBe('/images/second.webp')
    }
    finally {
      close()
    }
  })
})
