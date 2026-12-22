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
async function clipAfterPlay(play, { cssWidth = 1280, devicePixelRatio = 1 } = {}) {
  const dom = new JSDOM(`<!doctype html><html><body><figure class="doc-screenshot">
    <div class="lm-clip"><img class="lm-clip-poster" src="/images/docs/clip-poster-light.png" alt="">
    <video class="lm-managed-video" data-video-role="clip" data-theme-variant="light"
      data-video-src="/videos/docs/clip-light.mp4" data-video-src-2x="/videos/docs/clip-light-2x.mp4" width="1280" muted playsinline></video>
    </div></figure></body></html>`, { runScripts: 'outside-only', pretendToBeVisual: true })
  const { window } = dom
  const video = window.document.querySelector('video')
  Object.defineProperty(video, 'clientWidth', { value: cssWidth })
  Object.defineProperty(window, 'devicePixelRatio', { value: devicePixelRatio })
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
  return {
    video,
    close: () => window.close(),
  }
}

describe('site-media.js', () => {
  it.each([
    { cssWidth: 640, expectedSource: '/videos/docs/clip-light.mp4' },
    { cssWidth: 641, expectedSource: '/videos/docs/clip-light-2x.mp4' },
  ])('loads $expectedSource on a 2x display at $cssWidth CSS pixels', async ({ cssWidth, expectedSource }) => {
    const { video, close } = await clipAfterPlay(() => Promise.resolve(), { cssWidth, devicePixelRatio: 2 })
    try {
      expect(video.querySelector('source')?.getAttribute('src')).toBe(expectedSource)
    }
    finally {
      close()
    }
  })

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

/**
 * Build a scenes DOM wired with site-media.js and a deterministic timer queue so tests can
 * drive swipe gestures, focus/visibility transitions, and delayed auto-cycling without sleeping.
 */
async function createScenesFixture({
  reducedMotion = false,
  keys = ['first', 'second', 'third'],
  play = () => Promise.resolve(),
  loopTailMs,
} = {}) {
  const tailAttr = loopTailMs === undefined
    ? ''
    : ` data-loop-tail-ms="${loopTailMs}"`
  const tabHtml = keys
    .map((key, idx) => `<button role="tab" id="lm-scene-tab-${key}" aria-controls="lm-scene-panel-${key}" aria-selected="${idx === 0
      ? 'true'
      : 'false'}" tabindex="${idx === 0
      ? '0'
      : '-1'}">${key}</button>`)
    .join('')
  const panelHtml = keys
    .map((key, idx) => `<div class="lm-scene-panel${idx === 0
      ? ' is-active'
      : ''}" id="lm-scene-panel-${key}" role="tabpanel" aria-labelledby="lm-scene-tab-${key}"${idx === 0
      ? ''
      : ' aria-hidden="true" inert'}>
      <figure class="doc-screenshot"><div class="lm-clip"><img class="lm-clip-poster" src="/images/${key}.webp" alt="">
      <video class="lm-managed-video" data-video-role="scene" data-theme-variant="light" data-video-src="/videos/${key}.mp4"${tailAttr} width="1280" loop muted playsinline></video>
      <video class="lm-managed-video" data-video-role="scene" data-theme-variant="dark" data-video-src="/videos/${key}-dark.mp4"${tailAttr} width="1280" loop muted playsinline></video>
      </div></figure></div>`)
    .join('')

  const navHtml = keys.length > 1
    ? '<button type="button" class="lm-scene-nav lm-scene-nav--prev" aria-label="Previous scene"></button>'
    + '<button type="button" class="lm-scene-nav lm-scene-nav--next" aria-label="Next scene"></button>'
    : ''
  const autoCycleAttr = keys.length > 1
    ? 'true'
    : 'false'
  const dom = new JSDOM(`<!doctype html><html><body><section class="lm-scenes" data-auto-cycle="${autoCycleAttr}">
    <div class="lm-scene-tabs" role="tablist">${tabHtml}</div>
    <div class="lm-scene-viewport">${navHtml}<div class="lm-scene-stage">${panelHtml}</div></div>
  </section><button id="outside-btn">Outside</button></body></html>`, { runScripts: 'outside-only', pretendToBeVisual: true })
  const { window } = dom

  const timers = new Map()
  let nextTimerId = 1
  window.setTimeout = (fn, delay) => {
    const id = nextTimerId++
    timers.set(id, { fn, delay })
    return id
  }
  window.clearTimeout = (id) => {
    timers.delete(id)
  }

  window.matchMedia = () => ({
    matches: reducedMotion,
    addEventListener() {},
  })
  // The videos that the script played or paused, in order.
  const playCalls = []
  const pauseCalls = []
  window.HTMLMediaElement.prototype.load = () => {}
  window.HTMLMediaElement.prototype.pause = function () {
    pauseCalls.push(this)
  }
  window.HTMLMediaElement.prototype.play = function () {
    playCalls.push(this)
    return play(window, this)
  }

  window.eval(await bundledScript())

  const { document } = window
  const root = document.querySelector('.lm-scenes')
  const tabList = document.querySelector('.lm-scene-tabs')
  const stage = document.querySelector('.lm-scene-stage')
  const prevBtn = document.querySelector('.lm-scene-nav--prev')
  const nextBtn = document.querySelector('.lm-scene-nav--next')
  const tabs = Array.from(document.querySelectorAll('[role="tab"]'))
  const panels = Array.from(document.querySelectorAll('[role="tabpanel"]'))
  const videos = Array.from(document.querySelectorAll('video[data-theme-variant="light"]'))
  const darkVideos = Array.from(document.querySelectorAll('video[data-theme-variant="dark"]'))
  const outsideButton = document.querySelector('#outside-btn')

  const dispatchTouch = (target, type, { touches = [], changedTouches = [] }) => {
    const event = new window.Event(type, { bubbles: true, cancelable: true })
    Object.defineProperty(event, 'touches', { value: touches })
    Object.defineProperty(event, 'changedTouches', { value: changedTouches })
    target.dispatchEvent(event)
  }

  const swipe = (target, startX, startY, endX, endY, { multiTouch = false } = {}) => {
    const startTouches = multiTouch
      ? [
          { clientX: startX, clientY: startY },
          { clientX: startX + 20, clientY: startY },
        ]
      : [
          { clientX: startX, clientY: startY },
        ]
    dispatchTouch(target, 'touchstart', { touches: startTouches })
    dispatchTouch(target, 'touchmove', {
      touches: [
        { clientX: endX, clientY: endY },
      ],
    })
    dispatchTouch(target, 'touchend', {
      changedTouches: [
        { clientX: endX, clientY: endY },
      ],
    })
  }

  const activeKey = () => {
    const active = tabs.find(tab => tab.getAttribute('aria-selected') === 'true')
    return active?.id.replace('lm-scene-tab-', '')
  }

  const runTimers = () => {
    const snapshot = Array.from(timers.entries())
    timers.clear()
    for (const [, entry] of snapshot) entry.fn()
  }

  const setHidden = (hidden) => {
    Object.defineProperty(document, 'hidden', {
      configurable: true,
      get: () => hidden,
    })
    document.dispatchEvent(new window.Event('visibilitychange'))
  }

  return {
    window,
    root,
    tabList,
    stage,
    prevBtn,
    nextBtn,
    tabs,
    panels,
    videos,
    darkVideos,
    outsideButton,
    timers,
    playCalls,
    pauseCalls,
    dispatchTouch,
    swipe,
    activeKey,
    runTimers,
    setHidden,
    close: () => window.close(),
  }
}

describe('site-media.js scene swipe', () => {
  it('switches scenes on horizontal left and right swipes and wraps around', async () => {
    const fx = await createScenesFixture()
    try {
      expect(fx.activeKey()).toBe('first')
      fx.swipe(fx.stage, 260, 120, 140, 125)
      expect(fx.activeKey()).toBe('second')
      fx.swipe(fx.stage, 260, 120, 140, 118)
      expect(fx.activeKey()).toBe('third')
      fx.swipe(fx.stage, 260, 120, 140, 120)
      expect(fx.activeKey()).toBe('first')
      fx.swipe(fx.stage, 120, 120, 240, 122)
      expect(fx.activeKey()).toBe('third')
    }
    finally {
      fx.close()
    }
  })

  it('ignores vertical scrolls, short jitters, multi-touch gestures, and video controls', async () => {
    const fx = await createScenesFixture()
    try {
      // Mostly vertical scroll.
      fx.swipe(fx.stage, 200, 300, 140, 100)
      expect(fx.activeKey()).toBe('first')

      // Short horizontal jitter below threshold.
      fx.swipe(fx.stage, 200, 120, 170, 120)
      expect(fx.activeKey()).toBe('first')

      // Multi-touch pinch gesture.
      fx.swipe(fx.stage, 260, 120, 140, 120, { multiTouch: true })
      expect(fx.activeKey()).toBe('first')

      // Swipe starting on a video whose native controls are visible.
      fx.videos[0].controls = true
      fx.swipe(fx.videos[0], 260, 120, 140, 120)
      expect(fx.activeKey()).toBe('first')

      // Gesture interrupted by touchcancel must not switch on a stray touchend.
      fx.dispatchTouch(fx.stage, 'touchstart', {
        touches: [
          { clientX: 260, clientY: 120 },
        ],
      })
      fx.dispatchTouch(fx.stage, 'touchcancel', {})
      fx.dispatchTouch(fx.stage, 'touchend', {
        changedTouches: [
          { clientX: 100, clientY: 120 },
        ],
      })
      expect(fx.activeKey()).toBe('first')

      // Second finger added mid-gesture during touchmove cancels the swipe.
      fx.dispatchTouch(fx.stage, 'touchstart', {
        touches: [
          { clientX: 260, clientY: 120 },
        ],
      })
      fx.dispatchTouch(fx.stage, 'touchmove', {
        touches: [
          { clientX: 180, clientY: 120 },
          { clientX: 200, clientY: 120 },
        ],
      })
      fx.dispatchTouch(fx.stage, 'touchend', {
        changedTouches: [
          { clientX: 100, clientY: 120 },
        ],
      })
      expect(fx.activeKey()).toBe('first')
    }
    finally {
      fx.close()
    }
  })

  it('stops auto-cycling and restores looping after swipe or keyboard navigation', async () => {
    const swipeFx = await createScenesFixture()
    try {
      expect(swipeFx.videos[0].loop).toBe(false)
      swipeFx.swipe(swipeFx.stage, 260, 120, 140, 120)
      expect(swipeFx.activeKey()).toBe('second')
      expect(swipeFx.videos[1].loop).toBe(true)
      swipeFx.runTimers()
      swipeFx.videos[1].dispatchEvent(new swipeFx.window.Event('ended'))
      expect(swipeFx.timers.size).toBe(0)
    }
    finally {
      swipeFx.close()
    }

    const keyFx = await createScenesFixture()
    try {
      keyFx.tabs[0].dispatchEvent(new keyFx.window.KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
      expect(keyFx.activeKey()).toBe('second')
      expect(keyFx.videos[1].loop).toBe(true)
      keyFx.tabs[1].dispatchEvent(new keyFx.window.KeyboardEvent('keydown', { key: 'End', bubbles: true }))
      expect(keyFx.activeKey()).toBe('third')
      keyFx.tabs[2].dispatchEvent(new keyFx.window.KeyboardEvent('keydown', { key: 'Home', bubbles: true }))
      expect(keyFx.activeKey()).toBe('first')
      keyFx.tabs[0].dispatchEvent(new keyFx.window.KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }))
      expect(keyFx.activeKey()).toBe('third')
      keyFx.runTimers()
      keyFx.videos[2].dispatchEvent(new keyFx.window.Event('ended'))
      expect(keyFx.timers.size).toBe(0)
    }
    finally {
      keyFx.close()
    }
  })
})

describe('site-media.js scene auto-cycling, progress, arrows, and slide transitions', () => {
  it('advances promptly after a scene clip ends and wraps from the last scene back to the first', async () => {
    const fx = await createScenesFixture()
    try {
      expect(fx.root.dataset.autoCycle).toBe('true')
      expect(fx.videos[0].loop).toBe(false)

      fx.videos[0].dispatchEvent(new fx.window.Event('ended'))
      expect(fx.tabs[0].style.getPropertyValue('--lm-scene-progress')).toBe('1.0000')
      expect(fx.activeKey()).toBe('first')
      expect(fx.timers.size).toBe(1)

      fx.runTimers()
      expect(fx.activeKey()).toBe('second')
      expect(fx.panels[1].classList.contains('is-active')).toBe(true)
      // Run slide cleanup timer before ending the next scene.
      fx.runTimers()

      fx.videos[1].dispatchEvent(new fx.window.Event('ended'))
      fx.runTimers()
      expect(fx.activeKey()).toBe('third')
      fx.runTimers()

      // Wraps back to the first scene at the end.
      fx.videos[2].dispatchEvent(new fx.window.Event('ended'))
      fx.runTimers()
      expect(fx.activeKey()).toBe('first')
    }
    finally {
      fx.close()
    }
  })

  it('tracks playback progress on the active tab and clears it when auto-cycling stops', async () => {
    const fx = await createScenesFixture()
    try {
      Object.defineProperty(fx.videos[0], 'duration', { configurable: true, value: 10 })
      Object.defineProperty(fx.videos[0], 'currentTime', { configurable: true, writable: true, value: 4.5 })
      fx.videos[0].dispatchEvent(new fx.window.Event('timeupdate'))
      expect(fx.tabs[0].style.getPropertyValue('--lm-scene-progress')).toBe('0.4500')
      expect(fx.tabs[1].style.getPropertyValue('--lm-scene-progress')).toBe('0.0000')

      // Clicking the video stops auto-cycling and clears the tab progress bar.
      fx.videos[0].click()
      expect(fx.root.dataset.autoCycle).toBe('false')
      expect(fx.videos[0].loop).toBe(true)
      expect(fx.tabs[0].style.getPropertyValue('--lm-scene-progress')).toBe('0.0000')
      fx.videos[0].dispatchEvent(new fx.window.Event('ended'))
      expect(fx.timers.size).toBe(0)
    }
    finally {
      fx.close()
    }
  })

  /** Stub the playback position of a <video>: `duration` and `currentTime` in seconds. */
  const setPlayback = (video, duration, currentTime) => {
    Object.defineProperty(video, 'duration', { configurable: true, value: duration })
    Object.defineProperty(video, 'currentTime', { configurable: true, writable: true, value: currentTime })
  }

  it('ends a scene where its loop crossfade starts, holds that frame, and advances', async () => {
    const fx = await createScenesFixture({ loopTailMs: 1000 })
    try {
      const video = fx.videos[0]
      // The progress counts the 9 seconds before the 1-second crossfade of a 10-second clip.
      setPlayback(video, 10, 4.5)
      video.dispatchEvent(new fx.window.Event('timeupdate'))
      expect(fx.tabs[0].style.getPropertyValue('--lm-scene-progress')).toBe('0.5000')
      expect(fx.pauseCalls).not.toContain(video)
      expect(fx.timers.size).toBe(0)

      video.currentTime = 9
      video.dispatchEvent(new fx.window.Event('timeupdate'))
      expect(fx.pauseCalls).toContain(video)
      expect(fx.tabs[0].style.getPropertyValue('--lm-scene-progress')).toBe('1.0000')
      expect(fx.timers.size).toBe(1)
      fx.runTimers()
      expect(fx.activeKey()).toBe('second')
    }
    finally {
      fx.close()
    }
  })

  it('ignores a crossfade that is not shorter than its clip', async () => {
    const fx = await createScenesFixture({ loopTailMs: 1000 })
    try {
      const video = fx.videos[0]
      setPlayback(video, 1, 0.5)
      video.dispatchEvent(new fx.window.Event('timeupdate'))
      expect(fx.tabs[0].style.getPropertyValue('--lm-scene-progress')).toBe('0.5000')
      expect(fx.pauseCalls).not.toContain(video)
      expect(fx.timers.size).toBe(0)
    }
    finally {
      fx.close()
    }
  })

  it('restarts a scene that waits at its crossfade as a loop when the visitor clicks it', async () => {
    const fx = await createScenesFixture({ loopTailMs: 1000 })
    try {
      const video = fx.videos[0]
      setPlayback(video, 10, 9.5)
      video.dispatchEvent(new fx.window.Event('timeupdate'))
      expect(fx.timers.size).toBe(1)
      fx.playCalls.length = 0

      video.click()
      expect(fx.root.dataset.autoCycle).toBe('false')
      expect(video.loop).toBe(true)
      expect(video.currentTime).toBe(0)
      expect(fx.playCalls).toContain(video)
      expect(fx.timers.size).toBe(0)
      expect(fx.activeKey()).toBe('first')
    }
    finally {
      fx.close()
    }
  })

  it('keeps a scene that waits at its crossfade paused when the page shows again', async () => {
    const fx = await createScenesFixture({ loopTailMs: 1000 })
    try {
      const video = fx.videos[0]
      setPlayback(video, 10, 9)
      video.dispatchEvent(new fx.window.Event('timeupdate'))
      fx.setHidden(true)
      expect(fx.timers.size).toBe(0)
      fx.playCalls.length = 0

      fx.setHidden(false)
      expect(fx.playCalls).not.toContain(video)
      expect(video.currentTime).toBe(9)
      expect(fx.timers.size).toBe(1)
      fx.runTimers()
      expect(fx.activeKey()).toBe('second')
    }
    finally {
      fx.close()
    }
  })

  it('applies directional slide classes on swipe and arrow clicks and cleans them up after the transition', async () => {
    const fx = await createScenesFixture()
    try {
      // Swipe left -> forward slide (outgoing leaves to prev/left).
      fx.swipe(fx.stage, 260, 120, 140, 120)
      expect(fx.activeKey()).toBe('second')
      expect(fx.panels[0].classList.contains('is-leaving')).toBe(true)
      expect(fx.panels[0].classList.contains('is-leaving-to-prev')).toBe(true)
      expect(fx.panels[1].classList.contains('is-sliding')).toBe(true)

      fx.runTimers()
      expect(fx.panels[0].classList.contains('is-leaving')).toBe(false)
      expect(fx.panels[1].classList.contains('is-sliding')).toBe(false)

      // Prev arrow -> backward slide (outgoing leaves to next/right).
      fx.prevBtn.click()
      expect(fx.activeKey()).toBe('first')
      expect(fx.panels[1].classList.contains('is-leaving')).toBe(true)
      expect(fx.panels[1].classList.contains('is-leaving-to-next')).toBe(true)
      fx.runTimers()

      // Prev arrow from first wraps around to third, still sliding backward.
      fx.prevBtn.click()
      expect(fx.activeKey()).toBe('third')
      expect(fx.panels[0].classList.contains('is-leaving-to-next')).toBe(true)
      fx.runTimers()

      // Next arrow from third wraps around to first, sliding forward.
      fx.nextBtn.click()
      expect(fx.activeKey()).toBe('first')
      expect(fx.panels[2].classList.contains('is-leaving-to-prev')).toBe(true)
    }
    finally {
      fx.close()
    }
  })

  it('pauses the advance timer while hovering tabs, but keeps advancing while hovering prev/next buttons', async () => {
    const fx = await createScenesFixture()
    try {
      // Hovering the video itself does not block auto-advance.
      fx.root.dispatchEvent(new fx.window.Event('pointerenter'))
      fx.videos[0].dispatchEvent(new fx.window.Event('ended'))
      expect(fx.timers.size).toBe(1)

      // Hovering the prev/next arrow buttons keeps the pending advance running.
      fx.prevBtn.dispatchEvent(new fx.window.Event('pointerenter'))
      expect(fx.timers.size).toBe(1)
      fx.nextBtn.dispatchEvent(new fx.window.Event('pointerenter'))
      expect(fx.timers.size).toBe(1)

      // Hovering the tab bar pauses a pending advance until pointer leave.
      fx.tabList.dispatchEvent(new fx.window.Event('pointerenter'))
      expect(fx.timers.size).toBe(0)
      expect(fx.activeKey()).toBe('first')

      fx.tabList.dispatchEvent(new fx.window.Event('pointerleave'))
      expect(fx.timers.size).toBe(1)

      // Advancing still completes while the pointer remains over the next button.
      fx.runTimers()
      expect(fx.activeKey()).toBe('second')
      // Finish the slide fallback timer before ending the second clip.
      fx.runTimers()
      expect(fx.timers.size).toBe(0)

      // An ended event fired while hovering prev/next also schedules and advances normally.
      fx.videos[1].dispatchEvent(new fx.window.Event('ended'))
      expect(fx.timers.size).toBe(1)
      fx.runTimers()
      expect(fx.activeKey()).toBe('third')
    }
    finally {
      fx.close()
    }
  })

  it('pauses the advance timer while focus stays inside scenes and resumes once focus leaves', async () => {
    const fx = await createScenesFixture()
    try {
      fx.videos[0].dispatchEvent(new fx.window.Event('ended'))
      expect(fx.timers.size).toBe(1)

      fx.tabs[0].dispatchEvent(new fx.window.FocusEvent('focusin', { bubbles: true }))
      expect(fx.timers.size).toBe(0)

      // Moving focus to another tab inside the same scenes root stays paused.
      fx.tabs[0].dispatchEvent(new fx.window.FocusEvent('focusout', {
        bubbles: true,
        relatedTarget: fx.tabs[1],
      }))
      expect(fx.timers.size).toBe(0)

      // Moving focus outside the scenes root resumes the pending advance.
      fx.tabs[1].dispatchEvent(new fx.window.FocusEvent('focusout', {
        bubbles: true,
        relatedTarget: fx.outsideButton,
      }))
      expect(fx.timers.size).toBe(1)
      fx.runTimers()
      expect(fx.activeKey()).toBe('second')
    }
    finally {
      fx.close()
    }
  })

  it('pauses a pending advance when the tab becomes hidden and resumes when visible again', async () => {
    const fx = await createScenesFixture()
    try {
      fx.videos[0].dispatchEvent(new fx.window.Event('ended'))
      expect(fx.timers.size).toBe(1)

      fx.setHidden(true)
      expect(fx.timers.size).toBe(0)
      expect(fx.activeKey()).toBe('first')

      fx.setHidden(false)
      expect(fx.timers.size).toBe(1)
      fx.runTimers()
      expect(fx.activeKey()).toBe('second')
    }
    finally {
      fx.close()
    }
  })

  it('stops auto-cycling and shows controls when autoplay is refused on a scene', async () => {
    const fx = await createScenesFixture({
      play: window => Promise.reject(new window.DOMException('autoplay refused', 'NotAllowedError')),
    })
    try {
      // Let play() rejection microtask settle.
      await Promise.resolve()
      await Promise.resolve()
      expect(fx.videos[0].controls).toBe(true)
      expect(fx.videos[0].loop).toBe(true)
      expect(fx.root.dataset.autoCycle).toBe('false')
      fx.videos[0].dispatchEvent(new fx.window.Event('ended'))
      expect(fx.timers.size).toBe(0)
    }
    finally {
      fx.close()
    }
  })

  it('ignores ended events from inactive panels, mismatched theme variants, and single-scene roots', async () => {
    const fx = await createScenesFixture()
    try {
      // Inactive panel video ended.
      fx.videos[1].dispatchEvent(new fx.window.Event('ended'))
      expect(fx.timers.size).toBe(0)

      // Opposite theme variant on active panel ended.
      fx.darkVideos[0].dispatchEvent(new fx.window.Event('ended'))
      expect(fx.timers.size).toBe(0)
    }
    finally {
      fx.close()
    }

    const singleFx = await createScenesFixture({
      keys: ['only'],
    })
    try {
      expect(singleFx.videos[0].loop).toBe(true)
      expect(singleFx.root.dataset.autoCycle).toBe('false')
      singleFx.videos[0].dispatchEvent(new singleFx.window.Event('ended'))
      expect(singleFx.timers.size).toBe(0)
      singleFx.swipe(singleFx.stage, 260, 120, 140, 120)
      expect(singleFx.activeKey()).toBe('only')
    }
    finally {
      singleFx.close()
    }
  })

  it('stops auto-cycling and restores looping after manual tab click', async () => {
    const fx = await createScenesFixture()
    try {
      fx.tabs[1].click()
      expect(fx.activeKey()).toBe('second')
      expect(fx.root.dataset.autoCycle).toBe('false')
      expect(fx.videos[1].loop).toBe(true)
      // Finish the slide transition timer.
      fx.runTimers()

      fx.videos[1].dispatchEvent(new fx.window.Event('ended'))
      expect(fx.timers.size).toBe(0)
      expect(fx.activeKey()).toBe('second')
    }
    finally {
      fx.close()
    }
  })

  it('never auto-cycles or slides when prefers-reduced-motion is active', async () => {
    const fx = await createScenesFixture({ reducedMotion: true })
    try {
      expect(fx.videos[0].loop).toBe(true)
      expect(fx.root.dataset.autoCycle).toBe('false')
      fx.videos[0].dispatchEvent(new fx.window.Event('ended'))
      expect(fx.timers.size).toBe(0)
      expect(fx.activeKey()).toBe('first')

      fx.nextBtn.click()
      expect(fx.activeKey()).toBe('second')
      expect(fx.panels[1].classList.contains('is-sliding')).toBe(false)
      expect(fx.panels[0].classList.contains('is-leaving')).toBe(false)
    }
    finally {
      fx.close()
    }
  })
})
