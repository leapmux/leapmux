/// <reference types="vitest/globals" />
import { render, waitFor } from '@solidjs/testing-library'
import { createSignal, Show } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { motion } from '~/styles/tokens'
import { deferred, flush } from '~/test-support/async'
import { Dialog, DialogColumns } from './Dialog'
import * as styles from './Dialog.css'

// jsdom does not implement the native <dialog> API.
// Stub showModal so the component can mount without errors.
let originalShowModal: typeof HTMLDialogElement.prototype.showModal | undefined
let originalClose: typeof HTMLDialogElement.prototype.close

beforeAll(() => {
  if (!HTMLDialogElement.prototype.showModal) {
    originalShowModal = undefined
    HTMLDialogElement.prototype.showModal = vi.fn(function (this: HTMLDialogElement) {
      this.setAttribute('open', '')
    })
  }
  else {
    originalShowModal = HTMLDialogElement.prototype.showModal
  }

  originalClose = HTMLDialogElement.prototype.close
  HTMLDialogElement.prototype.close = function () {
    this.removeAttribute('open')
    this.dispatchEvent(new Event('close'))
  }
})

afterAll(() => {
  if (originalShowModal) {
    HTMLDialogElement.prototype.showModal = originalShowModal
  }
  HTMLDialogElement.prototype.close = originalClose
})

describe('dialog', () => {
  it('does not fire onClose when unmounted by parent', () => {
    const onClose = vi.fn()
    const [show, setShow] = createSignal(true)

    render(() => (
      <Show when={show()}>
        <Dialog title="Test" onClose={onClose}>
          <p>Content</p>
        </Dialog>
      </Show>
    ))

    // Unmount the dialog by toggling the signal
    setShow(false)

    // onClose should NOT have been called during cleanup
    expect(onClose).not.toHaveBeenCalled()
  })

  it('disables the X button when busy', () => {
    const onClose = vi.fn()

    const { getByRole } = render(() => (
      <Dialog title="Test" busy onClose={onClose}>
        <p>Content</p>
      </Dialog>
    ))

    const closeButton = getByRole('button', { name: 'Close' })
    expect(closeButton).toBeDisabled()
    closeButton.click()
    expect(onClose).not.toHaveBeenCalled()
  })

  it('closes on the close request Escape makes, when not busy', async () => {
    const onClose = vi.fn()
    const { container } = render(() => (
      <Dialog title="Test" onClose={onClose}>
        <p>Content</p>
      </Dialog>
    ))

    const dialog = container.querySelector('dialog')!
    const cancel = new Event('cancel', { bubbles: false, cancelable: true })
    dialog.dispatchEvent(cancel)
    // The native close skips the exit animation and ignores `busy`, so the
    // component takes the request over instead of letting it run.
    expect(cancel.defaultPrevented).toBe(true)
    // User-initiated close paths run an exit animation before calling
    // `onClose` (see `Dialog.tsx`'s `beginClose`); poll until it fires.
    await waitFor(() => expect(onClose).toHaveBeenCalled())
  })

  // An E2E check reads this attribute to tell a closing dialog from an opening one: the opacity and the animations
  // change in both.
  it('states data-closing from the close request until the parent unmounts it, and not before', () => {
    const { container } = render(() => (
      <Dialog title="Test" onClose={vi.fn()}>
        <p>Content</p>
      </Dialog>
    ))

    const dialog = container.querySelector('dialog')!
    expect(dialog.hasAttribute('data-closing')).toBe(false)
    dialog.dispatchEvent(new Event('cancel', { bubbles: false, cancelable: true }))
    // The marker is set in the same task as the close request.
    expect(dialog.hasAttribute('data-closing')).toBe(true)
  })

  it('states no data-closing for a close request while busy', () => {
    const { container } = render(() => (
      <Dialog title="Test" busy onClose={vi.fn()}>
        <p>Content</p>
      </Dialog>
    ))

    const dialog = container.querySelector('dialog')!
    dialog.dispatchEvent(new Event('cancel', { bubbles: false, cancelable: true }))
    expect(dialog.hasAttribute('data-closing')).toBe(false)
  })

  it('acts on no Escape of its own, so an inner layer can consume it', async () => {
    const onClose = vi.fn()
    const { container } = render(() => (
      <Dialog title="Test" onClose={onClose}>
        <p>Content</p>
      </Dialog>
    ))

    const dialog = container.querySelector('dialog')!
    const escape = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    dialog.dispatchEvent(escape)

    // The browser turns an unconsumed Escape into a close request aimed at the
    // TOPMOST layer, which is the open menu and not this dialog. A keydown
    // handler here would close the dialog under that menu, so there is none.
    expect(escape.defaultPrevented).toBe(false)
    await new Promise(resolve => setTimeout(resolve, motion.fast * 3))
    expect(onClose).not.toHaveBeenCalled()
    expect(dialog.hasAttribute('open')).toBe(true)
  })

  it('closes on backdrop click when not busy', async () => {
    const onClose = vi.fn()
    const { container } = render(() => (
      <Dialog title="Test" onClose={onClose}>
        <p>Content</p>
      </Dialog>
    ))

    const dialog = container.querySelector('dialog')!
    // Mock bounding rect so the click coordinates fall outside.
    dialog.getBoundingClientRect = () => ({
      top: 100,
      left: 100,
      right: 500,
      bottom: 500,
      width: 400,
      height: 400,
      x: 100,
      y: 100,
      toJSON: () => {},
    })
    // Simulate a full press+release on the backdrop (target is dialog, coordinates outside content).
    dialog.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, clientX: 10, clientY: 10 }))
    dialog.dispatchEvent(new MouseEvent('click', { bubbles: true, clientX: 10, clientY: 10 }))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
  })

  it('does not close on backdrop click when busy', () => {
    const onClose = vi.fn()
    const { container } = render(() => (
      <Dialog title="Test" busy onClose={onClose}>
        <p>Content</p>
      </Dialog>
    ))

    const dialog = container.querySelector('dialog')!
    dialog.getBoundingClientRect = () => ({
      top: 100,
      left: 100,
      right: 500,
      bottom: 500,
      width: 400,
      height: 400,
      x: 100,
      y: 100,
      toJSON: () => {},
    })
    dialog.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, clientX: 10, clientY: 10 }))
    dialog.dispatchEvent(new MouseEvent('click', { bubbles: true, clientX: 10, clientY: 10 }))
    expect(onClose).not.toHaveBeenCalled()
  })

  it('does not close when a drag started inside the dialog ends on the backdrop', () => {
    const onClose = vi.fn()
    const { container } = render(() => (
      <Dialog title="Test" onClose={onClose}>
        <p>Content</p>
      </Dialog>
    ))

    const dialog = container.querySelector('dialog')!
    dialog.getBoundingClientRect = () => ({
      top: 100,
      left: 100,
      right: 500,
      bottom: 500,
      width: 400,
      height: 400,
      x: 100,
      y: 100,
      toJSON: () => {},
    })
    const content = container.querySelector('p')!
    // Press starts inside the dialog content (e.g. beginning of a text selection).
    content.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, clientX: 300, clientY: 300 }))
    // Release ends on the backdrop — target is the dialog itself, coords outside content.
    dialog.dispatchEvent(new MouseEvent('click', { bubbles: true, clientX: 10, clientY: 10 }))
    expect(onClose).not.toHaveBeenCalled()
  })

  it('does not close when a drag started on the backdrop ends inside the dialog', () => {
    const onClose = vi.fn()
    const { container } = render(() => (
      <Dialog title="Test" onClose={onClose}>
        <p>Content</p>
      </Dialog>
    ))

    const dialog = container.querySelector('dialog')!
    dialog.getBoundingClientRect = () => ({
      top: 100,
      left: 100,
      right: 500,
      bottom: 500,
      width: 400,
      height: 400,
      x: 100,
      y: 100,
      toJSON: () => {},
    })
    // Press starts on the backdrop.
    dialog.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, clientX: 10, clientY: 10 }))
    // Release ends on the dialog content — click target is the content element.
    const content = container.querySelector('p')!
    content.dispatchEvent(new MouseEvent('click', { bubbles: true, clientX: 300, clientY: 300 }))
    expect(onClose).not.toHaveBeenCalled()
  })

  it('does not call onClose when native close event fires while busy', () => {
    const onClose = vi.fn()

    const { container } = render(() => (
      <Dialog title="Test" busy onClose={onClose}>
        <p>Content</p>
      </Dialog>
    ))

    const dialog = container.querySelector('dialog')!
    dialog.dispatchEvent(new Event('close'))
    expect(onClose).not.toHaveBeenCalled()
  })

  it('absorbs initial focus on the body container instead of the close button', () => {
    const onClose = vi.fn()

    const { container } = render(() => (
      <Dialog title="Test" onClose={onClose}>
        <form>
          <select data-testid="worker-select">
            <option>Worker 1</option>
          </select>
          <button type="submit">Create</button>
        </form>
      </Dialog>
    ))

    // The body <div> (tabindex=-1) owns initial focus so that neither the
    // close button nor any form control gains focus on open.
    const body = container.querySelector('dialog > div[tabindex="-1"]')!
    expect(document.activeElement).toBe(body)
  })

  it('triggers submit button on Enter key', () => {
    const onClose = vi.fn()
    const onSubmit = vi.fn((e: Event) => e.preventDefault())

    const { container } = render(() => (
      <Dialog title="Test" onClose={onClose}>
        <form onSubmit={onSubmit}>
          <input type="text" data-testid="text-input" />
          <button type="submit">Create</button>
        </form>
      </Dialog>
    ))

    const input = container.querySelector('input')!
    input.focus()
    const dialog = container.querySelector('dialog')!
    dialog.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    expect(onSubmit).toHaveBeenCalled()
    expect(onClose).not.toHaveBeenCalled()
  })

  /**
   * A popover mounts its children whether it is open or shut, so a dialog that
   * hosts one holds that popover's controls in its own subtree the whole time.
   *
   * Any dialog with a MarkdownEditor is in this position: the editor's
   * LinkPopover carries a `type="submit"` Save button. Answering Enter by
   * clicking the first submit button in the subtree therefore submitted a form
   * the user could not see, and nothing visible happened.
   */
  it('ignores a submit button that lives inside a popover', () => {
    const onClose = vi.fn()
    const hidden = vi.fn((e: Event) => e.preventDefault())
    const real = vi.fn((e: Event) => e.preventDefault())

    const { container } = render(() => (
      <Dialog title="Test" onClose={onClose}>
        {/* Ahead of the real form in document order, which is what made it win. */}
        <div popover="auto">
          <form onSubmit={hidden}>
            <button type="submit">Save link</button>
          </form>
        </div>
        <form onSubmit={real}>
          <input type="text" />
          <button type="submit">Create</button>
        </form>
      </Dialog>
    ))

    container.querySelector('input')!.focus()
    container.querySelector('dialog')!
      .dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))

    expect(hidden).not.toHaveBeenCalled()
    expect(real).toHaveBeenCalled()
  })

  it('leaves an Enter inside a popover to the popover', () => {
    // The search field of a SelectMenu selects a row on Enter. Solid delegates its handler to the document, so this
    // dialog sees the key first, and nothing marks it as handled yet.
    const submitHandler = vi.fn((event: Event) => event.preventDefault())
    const { container } = render(() => (
      <Dialog title="Test" onClose={() => {}}>
        <form onSubmit={submitHandler}>
          <div popover="auto"><input data-testid="search" /></div>
          <input data-testid="field" />
          <button type="submit">Submit</button>
        </form>
      </Dialog>
    ))
    const enter = (testId: string) => container.querySelector(`[data-testid="${testId}"]`)!.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    enter('search')
    expect(submitHandler).not.toHaveBeenCalled()
    enter('field')
    expect(submitHandler).toHaveBeenCalledOnce()
  })

  it('does not trigger submit on Enter when submit button is disabled', () => {
    const onClose = vi.fn()
    const onSubmit = vi.fn((e: Event) => e.preventDefault())

    const { container } = render(() => (
      <Dialog title="Test" onClose={onClose}>
        <form onSubmit={onSubmit}>
          <input type="text" />
          <button type="submit" disabled>Create</button>
        </form>
      </Dialog>
    ))

    const input = container.querySelector('input')!
    input.focus()
    const dialog = container.querySelector('dialog')!
    dialog.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('does not trigger submit on Enter when focused on a button', () => {
    const onClose = vi.fn()
    const onSubmit = vi.fn((e: Event) => e.preventDefault())

    const { container } = render(() => (
      <Dialog title="Test" onClose={onClose}>
        <form onSubmit={onSubmit}>
          <button type="button">Cancel</button>
          <button type="submit">Create</button>
        </form>
      </Dialog>
    ))

    const cancelBtn = container.querySelector('button[type="button"]') as HTMLButtonElement
    cancelBtn.focus()
    const dialog = container.querySelector('dialog')!
    dialog.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('does not close on a close request when busy', () => {
    const onClose = vi.fn()
    const { container } = render(() => (
      <Dialog title="Test" busy onClose={onClose}>
        <p>Content</p>
      </Dialog>
    ))

    const dialog = container.querySelector('dialog')!
    const cancel = new Event('cancel', { bubbles: false, cancelable: true })
    dialog.dispatchEvent(cancel)
    // Prevented even while busy: an unprevented request closes the element
    // itself, which would leave a mounted dialog the user cannot see.
    expect(cancel.defaultPrevented).toBe(true)
    expect(dialog.hasAttribute('open')).toBe(true)
    expect(onClose).not.toHaveBeenCalled()
  })

  it('does not trigger submit on Enter when focused on a textarea', () => {
    const onClose = vi.fn()
    const onSubmit = vi.fn((e: Event) => e.preventDefault())

    const { container } = render(() => (
      <Dialog title="Test" onClose={onClose}>
        <form onSubmit={onSubmit}>
          <textarea />
          <button type="submit">Create</button>
        </form>
      </Dialog>
    ))

    const textarea = container.querySelector('textarea')!
    textarea.focus()
    const dialog = container.querySelector('dialog')!
    dialog.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('does not trigger submit on Enter when busy', () => {
    const onClose = vi.fn()
    const onSubmit = vi.fn((e: Event) => e.preventDefault())

    const { container } = render(() => (
      <Dialog title="Test" busy onClose={onClose}>
        <form onSubmit={onSubmit}>
          <input type="text" />
          <button type="submit">Create</button>
        </form>
      </Dialog>
    ))

    const input = container.querySelector('input')!
    input.focus()
    const dialog = container.querySelector('dialog')!
    dialog.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true }))
    expect(onSubmit).not.toHaveBeenCalled()
  })

  // ----- DialogColumns layout ---------------------------------------------

  it('draws both panels of a DialogColumns in two-column mode', () => {
    const { container } = render(() => (
      <DialogColumns
        left={<span data-testid="left">L</span>}
        right={<span data-testid="right">R</span>}
      />
    ))
    expect(container.querySelector(`.${styles.twoColumn}`)).not.toBeNull()
    expect(container.querySelector(`.${styles.leftPanel}`)).not.toBeNull()
    expect(container.querySelector(`.${styles.rightPanel}`)).not.toBeNull()
    expect(container.querySelector('[data-testid="left"]')).not.toBeNull()
    expect(container.querySelector('[data-testid="right"]')).not.toBeNull()
  })

  it('skips the right panel of a DialogColumns in single-column mode, leaving no empty div', () => {
    const { container } = render(() => (
      <DialogColumns
        twoColumn={false}
        left={<span data-testid="left">L</span>}
        right={<span data-testid="right">R</span>}
      />
    ))
    // Single-column mode wraps left only; the rightPanel wrapper must not
    // be in the DOM at all (regression for the original
    // `<div class={twoColumn ? rightPanel : undefined}>` that emitted an
    // empty wrapper even when its content was hidden).
    expect(container.querySelector(`.${styles.singleColumn}`)).not.toBeNull()
    expect(container.querySelector(`.${styles.twoColumn}`)).toBeNull()
    expect(container.querySelector(`.${styles.rightPanel}`)).toBeNull()
    expect(container.querySelector('[data-testid="right"]')).toBeNull()
    expect(container.querySelector('[data-testid="left"]')).not.toBeNull()
  })

  it('skips the right panel of a DialogColumns when right is undefined, even in two-column mode', () => {
    const { container } = render(() => (
      <DialogColumns
        left={<span data-testid="left">L</span>}
      />
    ))
    // twoColumn defaults to true, but with no right child the rightPanel
    // wrapper still must not render — keeps the DOM clean for callers
    // that conditionally omit the right slot.
    expect(container.querySelector(`.${styles.twoColumn}`)).not.toBeNull()
    expect(container.querySelector(`.${styles.rightPanel}`)).toBeNull()
    expect(container.querySelector('[data-testid="left"]')).not.toBeNull()
  })

  it('does not access stale keyed Show accessor on cleanup', () => {
    const [state, setState] = createSignal<{ resolve: (v: boolean) => void } | null>({
      resolve: vi.fn(),
    })

    render(() => (
      <Show when={state()}>
        {accessor => (
          <Dialog
            title="Confirm"
            onClose={() => {
              // This would throw "stale value from <Show>" if the Dialog
              // fires onClose during its own cleanup after the Show unmounts.
              accessor().resolve(false)
              setState(null)
            }}
          >
            <p>Are you sure?</p>
          </Dialog>
        )}
      </Show>
    ))

    // Simulate the confirm flow: set state to null, which unmounts the Show.
    // Dialog.onCleanup calls dialogRef.close(), which fires the 'close' event.
    // Without the fix, this would call onClose -> accessor() -> throw.
    expect(() => setState(null)).not.toThrow()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('clears data-closing and allows retry when onClose returns false, resolves false, or rejects', async () => {
    vi.useFakeTimers()
    const responses: Array<() => boolean | Promise<boolean>> = [
      () => false,
      () => Promise.resolve(false),
      () => Promise.reject(new Error('rpc failed')),
    ]
    let call = 0
    const onClose = vi.fn(() => responses[call++]!())

    const { container } = render(() => (
      <Dialog title="Test" onClose={onClose}>
        <p>Content</p>
      </Dialog>
    ))

    const dialog = container.querySelector('dialog')!
    for (let attempt = 1; attempt <= responses.length; attempt++) {
      dialog.dispatchEvent(new Event('cancel', { bubbles: false, cancelable: true }))
      expect(dialog.hasAttribute('data-closing')).toBe(true)
      vi.advanceTimersByTime(motion.fast)
      await flush()
      expect(onClose).toHaveBeenCalledTimes(attempt)
      expect(dialog.hasAttribute('data-closing')).toBe(false)
    }
  })

  it('keeps data-closing set until unmount when async onClose resolves true', async () => {
    vi.useFakeTimers()
    const pending = deferred<boolean>()
    const onClose = vi.fn(() => pending.promise)

    const { container } = render(() => (
      <Dialog title="Test" onClose={onClose}>
        <p>Content</p>
      </Dialog>
    ))

    const dialog = container.querySelector('dialog')!
    dialog.dispatchEvent(new Event('cancel', { bubbles: false, cancelable: true }))
    expect(dialog.hasAttribute('data-closing')).toBe(true)
    vi.advanceTimersByTime(motion.fast)
    expect(onClose).toHaveBeenCalledTimes(1)
    expect(dialog.hasAttribute('data-closing')).toBe(true)

    pending.resolve(true)
    await flush()
    expect(dialog.hasAttribute('data-closing')).toBe(true)
  })

  it('cancels the pending close and clears data-closing when busy becomes true during motion.fast', () => {
    vi.useFakeTimers()
    const [busy, setBusy] = createSignal(false)
    const onClose = vi.fn()

    const { container } = render(() => (
      <Dialog title="Test" busy={busy()} onClose={onClose}>
        <p>Content</p>
      </Dialog>
    ))

    const dialog = container.querySelector('dialog')!
    dialog.dispatchEvent(new Event('cancel', { bubbles: false, cancelable: true }))
    expect(dialog.hasAttribute('data-closing')).toBe(true)

    // Flipping busy true before motion.fast expires aborts the close fade.
    setBusy(true)
    expect(dialog.hasAttribute('data-closing')).toBe(false)

    vi.advanceTimersByTime(motion.fast)
    expect(onClose).not.toHaveBeenCalled()
    expect(dialog.hasAttribute('data-closing')).toBe(false)
  })

  it('leaves the header heading without tabindex by default and supports opting in via headingRef and headingTabIndex', () => {
    const defaultRender = render(() => (
      <Dialog title="Default title" onClose={vi.fn()}>
        <p>Content</p>
      </Dialog>
    ))
    const defaultHeading = defaultRender.getByRole('heading', { level: 2, name: 'Default title' })
    expect(defaultHeading.hasAttribute('tabindex')).toBe(false)
    defaultRender.unmount()

    let captured: HTMLHeadingElement | undefined
    const optedIn = render(() => (
      <Dialog
        title="Focusable title"
        headingTabIndex={-1}
        headingRef={(el) => { captured = el }}
        onClose={vi.fn()}
      >
        <p>Content</p>
      </Dialog>
    ))
    const focusableHeading = optedIn.getByRole('heading', { level: 2, name: 'Focusable title' })
    expect(captured).toBe(focusableHeading)
    expect(focusableHeading.getAttribute('tabindex')).toBe('-1')
    captured!.focus()
    expect(document.activeElement).toBe(focusableHeading)
  })

  it('does not throw when a dynamic headingRef prop evaluates to undefined', () => {
    const [attach] = createSignal(false)
    const refCb = vi.fn()
    expect(() => render(() => (
      <Dialog
        title="Dynamic ref"
        headingRef={attach()
          ? refCb
          : undefined}
        onClose={vi.fn()}
      >
        <p>Content</p>
      </Dialog>
    ))).not.toThrow()
    expect(refCb).not.toHaveBeenCalled()
  })

  it('focuses the element returned by initialFocus on mount and falls back to the body container when it returns null or undefined', () => {
    let targetBtn: HTMLButtonElement | undefined
    const explicit = render(() => (
      <Dialog
        title="Explicit focus"
        initialFocus={() => targetBtn}
        onClose={vi.fn()}
      >
        <button type="button">First</button>
        <button ref={(el) => { targetBtn = el }} type="button">Safe</button>
      </Dialog>
    ))
    expect(document.activeElement).toBe(targetBtn)
    explicit.unmount()

    const fallback = render(() => (
      <Dialog
        title="Fallback focus"
        initialFocus={() => undefined}
        onClose={vi.fn()}
      >
        <button type="button">First</button>
      </Dialog>
    ))
    const body = fallback.container.querySelector('dialog > div[tabindex="-1"]')!
    expect(document.activeElement).toBe(body)
    fallback.unmount()

    const nullFallback = render(() => (
      <Dialog
        title="Null fallback focus"
        initialFocus={() => null}
        onClose={vi.fn()}
      >
        <button type="button">First</button>
      </Dialog>
    ))
    const nullBody = nullFallback.container.querySelector('dialog > div[tabindex="-1"]')!
    expect(document.activeElement).toBe(nullBody)
  })
})
