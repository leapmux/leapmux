import type { Locator } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { LENS, RAIL, RAIL_FILLER_MESSAGE, RAIL_TRACK, seedOverflowingConversation, THUMB } from './helpers/chatScrollRail'
import { COARSE_POINTER_METRICS, touchSwipe } from './helpers/touch'
import { CHAT_SCROLL_CONTAINER, chatScrollContainer, chatScrollTop, readAttached, sendMessage, visibleOnly, waitForAgentIdle } from './helpers/ui'

/**
 * The scroll rail's floating auto-hide, which is E2E-only by construction. Everything that
 * makes the `railIdle` class DO anything -- `opacity: 0`, `pointer-events: none`, the phone
 * gutters, and the media queries that scope all three -- is invisible to vitest: the unit
 * config inserts no stylesheet for a `.css.ts` import and jsdom evaluates no media query.
 * ChatScrollRail.test.tsx therefore pins only that the class flips; this pins that the class
 * and the gutters are scoped to the viewports they were meant for.
 *
 * The rail's geometry, marks, drag and seek are covered by 047; nothing here re-asserts them.
 */

/*
 * One message per test, not 047's two: 047 needs two jump marks and nothing here does, and
 * an agent turn is the most expensive thing in the suite.
 */

/**
 * A run of the page clock that comfortably outlasts the rail's idle window (RAIL_VISIBLE_IDLE_MS
 * in ~/components/chat/ChatView, 1200ms). Not imported: pulling a component into the e2e type
 * program drags `import.meta.env` with it, which that tsconfig does not model. Only a LOWER
 * bound is needed here, so a generous local value cannot make the test wrong -- if the window
 * ever grew past this, the test would stop proving anything rather than start failing.
 *
 * The test runs the page's fake clock instead of waiting: `clock.runFor` fires every timer that
 * falls due inside the run, the idle timer included, before it returns.
 */
const PAST_RAIL_IDLE_MS = 4000

/**
 * The fade state of the rail: its opacity, and how many transitions run on it. The idle class
 * fades the rail through a CSS transition that starts at once, so a rail that the idle timer just
 * faded still reads an opacity near 1 for a moment, but it already runs a transition.
 */
async function railFade(rail: Locator): Promise<{ opacity: string, transitions: number }> {
  return rail.evaluate(element => ({
    opacity: getComputedStyle(element).opacity,
    transitions: element.getAnimations().length,
  }))
}

/** A rail that is lit and runs no fade. */
const LIT_AND_SETTLED = { opacity: '1', transitions: 0 } as const

test.describe('chat scroll rail auto-hide', () => {
  test('fades the rail when scrolling stops and brings it back on the next scroll', async ({ page, authenticatedWorkspace, modelScript }) => {
    // A DESKTOP viewport (fine pointer, well above the phone breakpoint): auto-hide used to be
    // touch/narrow-only, but now applies on every screen. This test pins that it reaches desktop.
    await page.setViewportSize({ width: 1024, height: 600 })
    await seedOverflowingConversation(page, modelScript)

    const rail = page.locator(RAIL)

    // The idle window closes on its own; toHaveCSS retries to the global timeout, so this
    // needs no hand-rolled wait and no per-call timeout override.
    await expect(rail).toHaveCSS('opacity', '0')

    // A real user scroll relights it...
    await chatScrollContainer(page).hover()
    await page.mouse.wheel(0, -240)
    await expect(rail).toHaveCSS('opacity', '1')

    // ...and it fades again once that gesture goes quiet.
    await expect(rail).toHaveCSS('opacity', '0')
  })

  test('keeps the rail visible through a long touch coast', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 390, height: 450 })
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await page.clock.install()
    await page.reload()
    await seedOverflowingConversation(page, modelScript, 2)

    const rail = visibleOnly(page.locator(RAIL))
    const scroller = chatScrollContainer(page)
    await expect(rail).toHaveCSS('opacity', '0')
    const touchScroll = () => scroller.evaluate((element) => {
      const dispatchTouch = (type: string, touches: { clientX: number, clientY: number }[]) => {
        const event = new Event(type, { bubbles: true })
        Object.defineProperty(event, 'touches', { value: touches })
        element.dispatchEvent(event)
      }
      dispatchTouch('touchstart', [
        { clientX: 90, clientY: 100 },
      ])
      dispatchTouch('touchmove', [
        { clientX: 90, clientY: 124 },
      ])
      dispatchTouch('touchend', [])
    })
    const coastStep = () => scroller.evaluate((element) => {
      const before = element.scrollTop
      element.scrollTop = before - 8
      element.dispatchEvent(new Event('scroll'))
      return before - element.scrollTop
    })

    await touchScroll()
    await expect.poll(() => railFade(rail), 'the initial touch lights the rail').toEqual(LIT_AND_SETTLED)
    // The finger has lifted. Only the subsequent position changes can keep the rail visible.
    for (let step = 1; step <= 9; step++) {
      await page.clock.runFor(700)
      expect(await coastStep(), `the transcript moves on coast step ${step}`).toBe(8)
      expect(await railFade(rail), `the rail stays visible on coast step ${step}`).toEqual(LIT_AND_SETTLED)
    }

    await page.clock.runFor(PAST_RAIL_IDLE_MS)
    await expect(rail).toHaveCSS('opacity', '0')
    expect(await coastStep()).toBe(8)
    expect((await railFade(rail)).opacity, 'a bare scroll cannot show a rail that already faded').toBe('0')
    await touchScroll()
    await expect.poll(() => railFade(rail), 'a new touch lights the rail again').toEqual(LIT_AND_SETTLED)
  })

  test('fades on the original deadline when focus reveals a transcript control', async ({ page, authenticatedWorkspace, modelScript }) => {
    await page.setViewportSize({ width: 1024, height: 480 })
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await page.clock.install()
    await page.reload()
    await seedOverflowingConversation(page, modelScript, 2)
    const rail = visibleOnly(page.locator(RAIL))
    const list = chatScrollContainer(page)
    await page.mouse.move(0, 0)
    await page.clock.pauseAt(await page.evaluate(() => Date.now() + 100))
    // The seeded turns can leave a prior activity window. Begin the deadline check from idle.
    await page.clock.runFor(PAST_RAIL_IDLE_MS)
    await expect(rail).toHaveCSS('opacity', '0')

    // Page Down opens the rail at the bottom and prevents a native key scroll.
    // A wheel can start its own animation in WebKit, before the control receives focus.
    const beforeInput = await chatScrollTop(page)
    await list.dispatchEvent('keydown', { key: 'PageDown', bubbles: true, cancelable: true })
    await expect(rail).toHaveCSS('opacity', '1')
    await page.clock.runFor(1000)
    expect(await chatScrollTop(page), 'the opening key did not scroll').toBeCloseTo(beforeInput, 0)

    const focus = await list.evaluate((element) => {
      const viewTop = element.getBoundingClientRect().top
      const control = Array.from(element.querySelectorAll<HTMLButtonElement>('[data-chat-row-id] button'))
        .find(button => !button.disabled && button.getBoundingClientRect().bottom < viewTop
          && button.getBoundingClientRect().height > 0 && getComputedStyle(button).visibility !== 'hidden')
      if (control === undefined)
        throw new Error('No mounted transcript control lies above the view.')
      const top = element.scrollTop
      control.focus()
      return { before: top, receivedFocus: document.activeElement === control }
    })
    await page.clock.runFor(32)
    expect(focus.receivedFocus).toBe(true)
    await expect.poll(() => chatScrollTop(page)).toBeLessThan(focus.before)
    await page.clock.runFor(300)
    await expect(rail).toHaveCSS('opacity', '0')
  })

  test('keeps the rail lit while the cursor rests on it, and fades once it leaves', async ({ page, authenticatedWorkspace, modelScript }) => {
    // A parked cursor sends no pointermove, so nothing re-arms the host's activity window and
    // the rail used to fade out from under the reader sitting on it. Only a real browser
    // covers this: it needs the live idle timer, a real hover, and the CSS opacity it drives.
    await page.setViewportSize({ width: 1024, height: 600 })
    // The fake clock flows with real time until a step below runs it ahead. The reload starts the
    // app under it, so every timer and every `performance.now()` of the app reads the one clock.
    // This spec is in ISOLATED_CONTEXT_SPECS, because no API removes the clock from its context.
    await page.clock.install()
    await page.reload()
    await seedOverflowingConversation(page, modelScript)

    const rail = page.locator(RAIL)
    await expect(rail).toHaveCSS('opacity', '0')

    // Move onto the strip and STOP. Nothing further is dispatched from here on.
    const railBox = await rail.boundingBox()
    await page.mouse.move(railBox!.x + railBox!.width / 2, railBox!.y + railBox!.height / 2, { steps: 5 })
    await expect(rail).toHaveCSS('opacity', '1')

    // Well past the idle window the cursor has not moved, and the rail is still there.
    await expect.poll(() => railFade(rail), 'the fade-in ends').toEqual(LIT_AND_SETTLED)
    await expect(visibleOnly(page.locator(LENS))).toBeVisible()
    await page.clock.runFor(PAST_RAIL_IDLE_MS)
    expect(await railFade(rail), 'the idle window passed, and the rail under the cursor did not fade').toEqual(LIT_AND_SETTLED)

    // Pause the fake clock so stepping explicitly into the 8 px gutter exercises the 180 ms hover bridge deterministically.
    await page.clock.pauseAt(await page.evaluate(() => Date.now() + 100))
    await page.mouse.move(railBox!.x - 4, railBox!.y + railBox!.height / 2)
    await page.clock.runFor(90)
    await expect(visibleOnly(page.locator(LENS))).toBeVisible()

    // Moving onto the hover lens before the bridge closes cancels the timer and keeps the rail lit past the idle window.
    await page.mouse.move(railBox!.x - 100, railBox!.y + railBox!.height / 2)
    await page.clock.runFor(PAST_RAIL_IDLE_MS)
    await expect(visibleOnly(page.locator(LENS))).toBeVisible()
    expect(await railFade(rail), 'the idle window passed, and the rail stayed lit while hovering the lens').toEqual(LIT_AND_SETTLED)

    // Moving clearly past the lens hands it back to the window, which fades it.
    await page.mouse.move(railBox!.x - 360, railBox!.y + railBox!.height / 2)
    await page.clock.resume()
    await expect(rail).toHaveCSS('opacity', '0')
  })

  test('keeps the rail hidden while the agent auto-scrolls a streaming reply', async ({ page, authenticatedWorkspace, modelScript }) => {
    // The load-bearing case. The stick-to-bottom writes scrollTop on every streaming
    // commit; if those counted as scroll activity the rail would stay lit for the whole
    // response, which is most of the time a reader looks at the screen.
    await page.setViewportSize({ width: 1024, height: 600 })
    await seedOverflowingConversation(page, modelScript)

    const rail = page.locator(RAIL)
    await expect(rail).toHaveCSS('opacity', '0')

    // Start a turn WITHOUT touching the scroller. sendMessage types into the editor, a
    // sibling of the scroll container, so its keystrokes never reach the list's handlers.
    await modelScript.queue({ text: 'ok' })
    await sendMessage(page, modelScript.prompt(RAIL_FILLER_MESSAGE))

    // Sample every frame from inside the page: a round trip per sample could straddle the
    // window and miss a flash. `toHaveCSS('opacity', '0')` cannot express this at all --
    // it retries until it passes, which proves the value was 0 once, not that it was never
    // 1. Bounded by a frame budget so a stalled agent fails the assert instead of hanging.
    const observed = await page.evaluate(async ({ railSel, scrollerSel }) => {
      const rail = document.querySelector(railSel)!
      const scroller = document.querySelector(scrollerSel) as HTMLElement
      let autoScrolls = 0
      let last = scroller.scrollTop
      let maxOpacity = 0
      // Sample for the FULL frame budget, with no early-exit on an event count: capping at 8
      // auto-scrolls could end sampling before the 1.2s idle window ever exercised a flash, which
      // would make maxOpacity === 0 vacuously true for a fast agent. The frame cap is the bound.
      for (let frame = 0; frame < 900; frame++) {
        await new Promise(resolve => requestAnimationFrame(() => resolve(null)))
        if (scroller.scrollTop !== last) {
          last = scroller.scrollTop
          autoScrolls++
        }
        maxOpacity = Math.max(maxOpacity, Number.parseFloat(getComputedStyle(rail).opacity))
      }
      return { autoScrolls, maxOpacity }
    }, { railSel: RAIL, scrollerSel: CHAT_SCROLL_CONTAINER })

    // The auto-scroll really ran, so a maxOpacity of 0 is evidence and not a vacuous pass.
    expect(observed.autoScrolls).toBeGreaterThan(0)
    expect(observed.maxOpacity).toBe(0)

    await waitForAgentIdle(page)
  })

  test('keeps the message list gutters uniform above the phone breakpoint', async ({ page, authenticatedWorkspace }) => {
    // Only the PHONE breakpoint shrinks the gutters (reclaiming text width on a narrow
    // viewport). Above it both sides match, so a desktop column stays balanced.
    const scroller = chatScrollContainer(page)
    await expect(scroller).toBeVisible()

    await page.setViewportSize({ width: 900, height: 600 })
    await expect(scroller).toHaveCSS('padding-left', '16px')
    await expect(scroller).toHaveCSS('padding-right', '16px')

    // Below the phone breakpoint the text column reclaims 24px in total.
    await page.setViewportSize({ width: 600, height: 600 })
    await expect(scroller).toHaveCSS('padding-left', '12px')
    await expect(scroller).toHaveCSS('padding-right', '4px')
  })

  test('fills the gutter exactly, centring its visuals and clearing the message column', async ({ page, authenticatedWorkspace, modelScript }) => {
    // The rail owns the gutter and nothing else. That places its visuals down the
    // gutter's middle AND keeps the column off the message content -- the rail
    // overlays a row from outside its stacking context and is hit-testable while
    // faded, so anything it covers it takes from the text and the row action
    // buttons underneath. Only a real browser resolves the width against the
    // tokens; the rail needs content to overflow before it renders at all.
    await page.setViewportSize({ width: 1024, height: 600 })
    await seedOverflowingConversation(page, modelScript)

    const thumb = page.locator(THUMB)
    await expect(thumb).toBeVisible()

    const thumbBox = await thumb.boundingBox()
    const railBox = await page.locator(RAIL).boundingBox()
    const gutter = await chatScrollContainer(page).evaluate((el) => {
      const rect = el.getBoundingClientRect()
      const paddingRight = Number.parseFloat(globalThis.getComputedStyle(el).paddingRight)
      // Where the message column stops, and how wide the strip beyond it is.
      return { contentRight: rect.right - paddingRight, width: paddingRight, right: rect.right }
    })

    // The column is the gutter: it starts where the content stops and runs to the edge.
    expect(gutter.width).toBeGreaterThan(0)
    expect(Math.abs(railBox!.x - gutter.contentRight)).toBeLessThanOrEqual(1)
    expect(Math.abs(railBox!.width - gutter.width)).toBeLessThanOrEqual(1)
    expect(Math.abs((railBox!.x + railBox!.width) - gutter.right)).toBeLessThanOrEqual(1)

    // And the thumb runs down its middle.
    expect(Math.abs((thumbBox!.x + thumbBox!.width / 2) - (railBox!.x + railBox!.width / 2)))
      .toBeLessThanOrEqual(1)

    // The rail paints NO surface. The column is far wider than the marks it draws,
    // so ANY paint on it tints a strip of the message text beside them -- which is
    // the regression this guards.
    //
    // All four properties, not the fill alone: a gradient lands in `background-image`
    // and leaves `background-color` transparent, and a border or a shadow tints the
    // same strip from the same element. A guard on one property would pass while the
    // strip came back through another.
    const paint = await page.locator(RAIL).evaluate((el) => {
      const s = globalThis.getComputedStyle(el)
      return {
        color: s.backgroundColor,
        image: s.backgroundImage,
        border: s.borderStyle,
        shadow: s.boxShadow,
      }
    })
    // An unset background computes to fully transparent, and every colour a rule
    // could set differs from it.
    expect(paint, `rail paint was ${JSON.stringify(paint)}`).toEqual({
      color: 'rgba(0, 0, 0, 0)',
      image: 'none',
      border: 'none',
      shadow: 'none',
    })

    // The thumb outline spans the full width of the rail column.
    expect(Math.abs(thumbBox!.width - railBox!.width)).toBeLessThanOrEqual(1)

    // A row's FLOATING actions sit clear of that column. Here the column IS the gutter,
    // so there is nothing to clear and they sit flush at the content edge.
    //
    // Scoped to a band row inside the scroller: only a row that gives its whole width to
    // the content floats its actions absolutely, so a user row's toolbar -- which is
    // in-flow in a mirrored grid -- reads `right: auto` and would prove nothing.
    //
    // Read through readAttached: this toolbar is inside a chat row, and a row that
    // remounts between the resolve and the read reports no computed style at all.
    const toolbarRight = () => readAttached(
      chatScrollContainer(page).locator('[data-band] [data-testid="message-toolbar"]').first(),
      'the row toolbar inset',
      (matches) => {
        const el = matches.find(candidate => candidate.isConnected)
        return el
          ? globalThis.getComputedStyle(el).right
          : null
      },
    )
    expect(await toolbarRight()).toBe('0px')

    // Below the phone breakpoint the gutter shrinks to 4px but the column keeps its
    // floor, so it overhangs the message text by 12px. The rail wins every pointer event
    // in its own box, so anything left under that overhang is unreachable -- the actions
    // move in by exactly the overhang. Asserted from the same page: the rail itself
    // unmounts at this width (resolveScrollbarOwner stops naming it the owner), but the
    // inset reads the tokens on the chat root, which do not depend on the rail rendering.
    await page.setViewportSize({ width: 600, height: 600 })
    await expect.poll(toolbarRight).toBe('12px')
  })

  test('stays hit-testable on a fine pointer but rejects a click on the faded rail', async ({ page, authenticatedWorkspace, modelScript }) => {
    // The faded rail stays hit-testable on a fine pointer (pointer-events: auto) so a
    // pointermove onto it can relight it -- but a CLICK on the faded rail is rejected at the
    // pointer handler: you can't click what you can't see. The next click, rail now lit, jumps.
    await page.setViewportSize({ width: 1024, height: 600 })
    await seedOverflowingConversation(page, modelScript)

    const rail = page.locator(RAIL)
    await expect(rail).toHaveCSS('opacity', '0')
    await expect(rail).toHaveCSS('pointer-events', 'auto')

    const railBox = await rail.boundingBox()
    const clickX = railBox!.x + railBox!.width / 2
    const clickY = railBox!.y + railBox!.height - 6

    await chatScrollContainer(page).evaluate((el: HTMLElement) => {
      el.scrollTop = 0
    })

    // A real mouse.click() MOVES to the target first, firing a pointermove over the strip that
    // relights the faded rail before the press lands. To exercise the faded rejection, dispatch a
    // bare pointerdown directly on the rail element: no implicit pointermove, so the rail is still
    // faded when the handler reads it. The grab is rejected and the rail lights (onActivity), but
    // scrollTop stays at 0.
    await page.evaluate(({ railSel, x, y }) => {
      const el = document.querySelector(railSel)!
      el.dispatchEvent(new PointerEvent('pointerdown', {
        bubbles: true,
        clientX: x,
        clientY: y,
        pointerId: 1,
      }))
    }, { railSel: RAIL, x: clickX, y: clickY })
    await expect(rail).toHaveCSS('opacity', '1')
    await expect.poll(() => chatScrollTop(page)).toBe(0)

    // SECOND click on the now-LIT rail: the track-click jump goes through. A click near the
    // bottom of the strip seeks toward the end, so scrollTop must move off zero.
    await page.mouse.click(clickX, clickY)
    await expect.poll(() => chatScrollTop(page)).toBeGreaterThan(0)
  })

  // Device-metrics emulation is the only way to get `(pointer: coarse)` -- see
  // COARSE_POINTER_METRICS. Scoped to the one test that needs it: `test.use` at describe level
  // takes per-test context options and needs no change to playwright.config.ts.
  test.describe('on a coarse pointer', () => {
    test.use(COARSE_POINTER_METRICS)

    test('makes the idle rail inert, so its strip cannot swallow a tap', async ({ page, authenticatedWorkspace, modelScript }) => {
      // A finger needs a whole target, so on a coarse pointer the rail's column floors at
      // 24px -- against a 4px phone gutter, that overlaps 20px of message content. An
      // INVISIBLE strip that still took pointer events would turn a tap on the text into a
      // track-click jump, so going inert while idle is what makes that overlap acceptable.
      // The row's own floating actions are inset by the same overhang, so they stay clear
      // of it whether the rail is inert or not.
      await seedOverflowingConversation(page, modelScript)

      const rail = page.locator(RAIL)
      await expect(rail).toHaveCSS('opacity', '0')
      await expect(rail).toHaveCSS('pointer-events', 'none')

      // And the column is a whole finger wide, not the 4px gutter under it. A track
      // click and a thumb drag can land nowhere else, so the gutter alone would leave
      // them unhittable -- this is the one place the coarse floor is observable.
      await expect(rail).toHaveCSS('width', '24px')

      // The painted track stays right-aligned at 16px inside the 24px touch column,
      // leaving the extra 8px on the left as a transparent hit apron.
      const track = visibleOnly(page.locator(RAIL_TRACK))
      await expect(track).toHaveCSS('width', '16px')
      const railBox = await rail.boundingBox()
      const trackBox = await track.boundingBox()
      expect(railBox).not.toBeNull()
      expect(trackBox).not.toBeNull()
      expect(Math.abs((trackBox!.x + trackBox!.width) - (railBox!.x + railBox!.width))).toBeLessThanOrEqual(1)
    })

    test('wakes and fades the rail after a touch swipe on a coarse pointer', async ({ page, authenticatedWorkspace, modelScript }) => {
      await seedOverflowingConversation(page, modelScript, 2)

      const rail = page.locator(RAIL)
      await expect(rail).toHaveCSS('opacity', '0')
      await expect(rail).toHaveCSS('pointer-events', 'none')

      const scroller = chatScrollContainer(page)
      const box = await scroller.boundingBox()
      expect(box).not.toBeNull()
      const swipeX = box!.x + box!.width / 3
      await touchSwipe(page, {
        from: { x: swipeX, y: box!.y + box!.height * 0.7 },
        to: { x: swipeX, y: box!.y + box!.height * 0.5 },
      })

      await expect(rail).toHaveCSS('opacity', '1')
      await expect(rail).toHaveCSS('opacity', '0')
      await expect(rail).toHaveCSS('pointer-events', 'none')
    })
  })
})
