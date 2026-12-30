import type { Component, JSX } from 'solid-js'
import X from 'lucide-solid/icons/x'
import { createEffect, createSignal, onCleanup, onMount, Show } from 'solid-js'
import { motion } from '~/styles/tokens'
import * as styles from './Dialog.css'
import { IconButton, IconButtonState } from './IconButton'
import { hostToasts } from './toastLayer'
import { createViewerActions } from './viewerActions'
import { ViewerHeader } from './ViewerHeader'

/**
 * Handler invoked after the exit animation finishes. A function returning
 * `false` (or a Promise that resolves to `false` or rejects) aborts the close
 * and restores the dialog visibly; any other return value (including arrow
 * shorthands like `() => setOpen(null)`) completes the close as before.
 */
export type DialogCloseHandler = (() => void) | (() => boolean | Promise<boolean | void>)

function isPromiseLike(value: unknown): value is PromiseLike<unknown> {
  return value !== null && (typeof value === 'object' || typeof value === 'function') && typeof (value as { then?: unknown }).then === 'function'
}

interface DialogProps {
  'title': string
  'tall'?: boolean
  'wide'?: boolean
  'huge'?: boolean
  'viewer'?: boolean
  'busy'?: boolean
  'class'?: string
  'data-testid'?: string
  'headerActions'?: JSX.Element
  'headingRef'?: ((el: HTMLHeadingElement) => void) | undefined
  'headingTabIndex'?: number | undefined
  'initialFocus'?: (() => HTMLElement | null | undefined) | undefined
  'onClose': DialogCloseHandler
  /** Each key that somebody presses in the dialog, also on its close button. */
  'onKeyDown'?: ((event: KeyboardEvent) => void) | undefined
  'children': JSX.Element
}

// The open animation's starting values (opacity + transform via
// `@starting-style`) come from @knadh/oat's `dialog.css`, and the
// transition that animates them is ours, in Dialog.css.ts. We
// own the close animation here: Solid removes the dialog from the
// DOM the instant the parent's `<Show>` flips, so an exit transition
// keyed off `[open]` being removed never gets to play.
// `beginClose` flips a `closing` marker class that:
//   - reverts the dialog's opacity/transform to Oat's
//     @starting-style values, which the transition in Dialog.css.ts
//     animates (smooth dialog fade-out), and
//   - triggers our `backdropExit` keyframe so the dim overlay fades
//     out alongside the dialog.
// `onClose` is then deferred by `motion.fast` ms (matching both
// durations) so the parent unmounts only after the exit has played.

export const Dialog: Component<DialogProps> = (props) => {
  let dialogRef!: HTMLDialogElement
  let bodyRef!: HTMLDivElement
  let unmounting = false
  let pointerDownOnBackdrop = false
  let closeTimer: ReturnType<typeof setTimeout> | undefined
  let releaseToasts: (() => void) | undefined
  // Drives the `.closing` marker class -- see Dialog.css.ts for the
  // rules it triggers (dialog fade-out + backdrop exit keyframe).
  // Also doubles as a re-entrancy guard so a second Escape / backdrop
  // click while the timer is still running doesn't re-arm beginClose.
  const [closing, setClosing] = createSignal(false)

  const isOutsideDialogRect = (clientX: number, clientY: number) => {
    const rect = dialogRef.getBoundingClientRect()
    return clientX < rect.left || clientX > rect.right || clientY < rect.top || clientY > rect.bottom
  }

  // If the dialog enters busy state while its exit animation is still pending
  // (e.g. Escape followed quickly by clicking Confirm), abort the pending close
  // and restore visibility immediately so the in-flight action stays visible.
  createEffect(() => {
    if (props.busy && closeTimer !== undefined) {
      clearTimeout(closeTimer)
      closeTimer = undefined
      setClosing(false)
    }
  })

  const handleCloseResult = (result: unknown) => {
    if (result === false) {
      if (!unmounting)
        setClosing(false)
      return
    }
    if (isPromiseLike(result)) {
      void result.then(
        (closed) => {
          if (closed === false && !unmounting)
            setClosing(false)
        },
        () => {
          if (!unmounting)
            setClosing(false)
        },
      )
    }
  }

  // Set `.closing` so both the dialog's fade-out (the transition in
  // Dialog.css.ts animating opacity/transform back to @starting-style values) and
  // the backdrop's exit keyframe run against the still-mounted
  // dialog. Wait `motion.fast` ms before letting the parent unmount
  // us so the exit animations have time to play; the dialog stays in
  // the top layer until `onCleanup` calls `dialogRef.close()`.
  const beginClose = () => {
    if (closing() || props.busy)
      return
    setClosing(true)
    closeTimer = setTimeout(() => {
      closeTimer = undefined
      if (unmounting)
        return
      if (props.busy) {
        setClosing(false)
        return
      }
      handleCloseResult(props.onClose())
    }, motion.fast)
  }

  // The platform's close request -- Escape, and the Android back gesture --
  // arrives as `cancel`, and it arrives ONLY when this dialog is the innermost
  // open layer. The browser sends a close request to the topmost element of
  // the top layer, so an open popover (a `DropdownMenu` inside this dialog)
  // takes it first, and a handler that already consumed the key (see
  // `PreferencesSearch`, which clears the query instead) cancels the request
  // before the browser makes it.
  //
  // That layering is why nothing here binds Escape itself. An app-level Escape
  // handler runs on the propagation path, which knows the DOM tree but not the
  // top layer, so it closes this dialog while a menu above it is still open.
  //
  // Prevent the native close and take our own path instead. The native one
  // skips the exit animation, and it closes the element behind this
  // component's back: a `busy` dialog would go invisible while the parent
  // `<Show>` still held it mounted. `beginClose` refuses both.
  const handleCancel = (e: Event) => {
    e.preventDefault()
    beginClose()
  }

  const handleKeyDown = (e: KeyboardEvent) => {
    if (
      e.key === 'Enter'
      && !e.defaultPrevented
      && !e.isComposing
      && !e.shiftKey && !e.ctrlKey && !e.altKey && !e.metaKey
      && !props.busy
    ) {
      // An open popover owns its keys: Enter in the search field of a `SelectMenu` selects a row. Its handler cannot
      // prevent this one, because Solid delegates the handler to the document, which gets the key after this dialog.
      if (e.target instanceof Element && e.target.closest('[popover]'))
        return
      const active = document.activeElement
      if (active instanceof HTMLTextAreaElement || active instanceof HTMLButtonElement || active instanceof HTMLAnchorElement)
        return
      // The first submit button that is NOT inside a popover. A popover mounts
      // its children whether it is open or shut, so a dialog that hosts one --
      // any dialog with a MarkdownEditor, whose LinkPopover holds a
      // `type="submit"` Save button -- otherwise answers a bare Enter by
      // clicking a form the user cannot see.
      //
      // A scan rather than one `:not([popover] *)` selector: `:not()` with a
      // descendant argument needs Selectors 4 support, which the jsdom matcher
      // the unit tests run on does not have.
      const submitBtn = [
        ...dialogRef.querySelectorAll('button[type="submit"]'),
      ]
        .find(el => !el.closest('[popover]')) as HTMLButtonElement | undefined
      if (submitBtn && !submitBtn.disabled) {
        e.preventDefault()
        submitBtn.click()
      }
    }
  }

  onMount(() => {
    dialogRef.showModal()
    releaseToasts = hostToasts(dialogRef)
    // Absorb initial focus on the body container (tabindex=-1) by default so that
    // neither the close button nor any form control gains focus on open.
    // Callers can override this explicitly via `initialFocus` (e.g., to focus
    // a heading or safe default button).
    ;(props.initialFocus?.() ?? bodyRef).focus()
    dialogRef.addEventListener('keydown', handleKeyDown)
    dialogRef.addEventListener('cancel', handleCancel)
  })
  onCleanup(() => {
    unmounting = true
    if (closeTimer)
      clearTimeout(closeTimer)
    dialogRef.removeEventListener('keydown', handleKeyDown)
    dialogRef.removeEventListener('cancel', handleCancel)
    releaseToasts?.()
    if (dialogRef.open) {
      dialogRef.close()
    }
  })

  const viewerActions = createViewerActions()
  const closeButton = () => (
    <IconButton
      icon={X}
      size={props.viewer ? 'lg' : 'sm'}
      {...(props.viewer ? {} : { class: styles.closeButton })}
      state={props.busy ? IconButtonState.Disabled : IconButtonState.Enabled}
      onClick={beginClose}
      aria-label="Close"
    />
  )

  return (
    <dialog
      ref={dialogRef}
      class={`${styles.standard}${props.tall
        ? ` ${styles.tall}`
        : ''}${props.wide
        ? ` ${styles.wide}`
        : ''}${props.huge
        ? ` ${styles.huge}`
        : ''}${props.class
        ? ` ${props.class}`
        : ''}`}
      classList={{
        [styles.closing]: closing(),
      }}
      data-testid={props['data-testid']}
      data-busy={props.busy ? '' : undefined}
      // The closing state under a stable name: the marker class above is a hashed name, and the opacity and the
      // animations change while the dialog opens as well as while it closes.
      data-closing={closing()
        ? ''
        : undefined}
      aria-label={props.title}
      onKeyDown={event => props.onKeyDown?.(event)}
      onPointerDown={(e) => {
        // Only treat this as a backdrop press if the pointer went down directly
        // on the dialog element in the ::backdrop area. Presses that start
        // inside the dialog content (e.g. the start of a text selection drag)
        // must not be treated as backdrop interactions, even if the release
        // lands on the backdrop.
        pointerDownOnBackdrop = e.target === dialogRef && isOutsideDialogRect(e.clientX, e.clientY)
      }}
      onClick={(e) => {
        // Close on backdrop click: require both press and release to land on
        // the backdrop, so drags that end on the backdrop don't dismiss.
        const startedOnBackdrop = pointerDownOnBackdrop
        pointerDownOnBackdrop = false
        if (startedOnBackdrop && e.target === dialogRef && !props.busy && isOutsideDialogRect(e.clientX, e.clientY)) {
          beginClose()
        }
      }}
      onClose={() => {
        if (!unmounting && !props.busy)
          void props.onClose()
      }}
    >
      <Show
        when={props.viewer}
        fallback={(
          <header class={styles.header}>
            <h2 ref={el => props.headingRef?.(el)} tabIndex={props.headingTabIndex}>{props.title}</h2>
            {props.headerActions}
            {closeButton()}
          </header>
        )}
      >
        <ViewerHeader title={props.title}>
          {viewerActions.actions()}
          {closeButton()}
        </ViewerHeader>
      </Show>
      <div ref={bodyRef} class={styles.body} classList={{ [styles.viewerBody]: props.viewer }} tabindex={-1}>
        {props.viewer ? <viewerActions.Provider>{props.children}</viewerActions.Provider> : props.children}
      </div>
    </dialog>
  )
}

/** Wraps the top form controls with vertical gap. */
export const DialogTopSection: Component<{ children: JSX.Element }> = props => (
  <div class={styles.topSection}>{props.children}</div>
)

/** Two-column responsive grid for the top row of form controls. */
export const DialogTopRow: Component<{ children: JSX.Element }> = props => (
  <div class={styles.topTwoColumn}>{props.children}</div>
)

/** Switchable one/two-column layout for the main dialog content area. */
export const DialogColumns: Component<{
  twoColumn?: boolean
  left: JSX.Element
  right?: JSX.Element
}> = (props) => {
  return (
    <div class={props.twoColumn !== false
      ? styles.twoColumn
      : styles.singleColumn}
    >
      <div class={styles.leftPanel}>{props.left}</div>
      <Show when={props.twoColumn !== false && props.right}>
        <div class={styles.rightPanel}>{props.right}</div>
      </Show>
    </div>
  )
}
