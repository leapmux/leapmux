import type { Accessor } from 'solid-js'
import { createEffect, createSignal, onCleanup, untrack } from 'solid-js'
import { focusElementForSoftKeyboard } from '~/lib/softKeyboard'

export interface InlineRenameSessionOptions<T> {
  /** Stable key identifying a row across reactive object updates (e.g. `tabKey`). */
  keyOf: (item: T) => string
  /** Current display label used as the initial input text and unchanged check. */
  labelOf: (item: T) => string
  /** Live lookup by key, resolved at gesture time rather than setup time. */
  lookup: (key: string) => T | undefined
  /** Whether the item can be renamed right now. */
  canRename: (item: T) => boolean
  /** Persist a trimmed, changed title. */
  onCommit: (item: T, nextTitle: string) => void
  /**
   * Optional registration with the shell's tab-editing registry so automatic
   * composer/terminal focus yields while this rename input is open.
   */
  registerEditing?: (isEditing: () => boolean) => (() => void) | void
}

export interface StartInlineRenameOptions {
  /**
   * Focus and select the mounted `<input>` synchronously inside the current
   * pointer/click gesture so mobile browsers raise the on-screen keyboard.
   *
   * Leave `false` (the default) when opening from a popover menu item: closing
   * that popover hands focus back to the trigger right after `startEditing`,
   * so the input waits a frame before taking focus and `renameHeldCaret` stays
   * false through that return focus.
   */
  focusSync?: boolean
}

export interface InlineRenameSession<T> {
  editingKey: Accessor<string | null>
  editingValue: Accessor<string>
  setEditingValue: (value: string) => void
  canRename: (item: T) => boolean
  startEditing: (item: T, opts?: StartInlineRenameOptions) => boolean
  commitEdit: (item: T) => void
  cancelEdit: () => void
  bindInput: (el: HTMLInputElement) => void
  onInputFocus: () => void
}

/**
 * Shared inline-rename state and gesture-driven commit lifecycle for tab rows
 * in both `TabBar` and `WorkspaceTabTree`.
 *
 * Commits on a USER GESTURE outside the input (`pointerdown` or `focusin`
 * after the input has held the caret), never on a bare `blur`: automatic
 * focus from a freshly switched terminal, composer, or draft swap blurs the
 * input without the user leaving it.
 */
export function createInlineRenameSession<T>(opts: InlineRenameSessionOptions<T>): InlineRenameSession<T> {
  const [editingKey, setEditingKey] = createSignal<string | null>(null)
  const [editingValue, setEditingValue] = createSignal('')
  /**
   * Whether the rename input has held the caret since this rename opened.
   *
   * A focus change counts as the user leaving only after this: opening rename
   * from a popover menu closes the popover and hands focus back to the row,
   * which would otherwise look like a departure and commit immediately.
   */
  const [renameHeldCaret, setRenameHeldCaret] = createSignal(false)

  let renameInputEl: HTMLInputElement | undefined
  let openWithSyncFocus = false

  createEffect(() => {
    const deregister = opts.registerEditing?.(() => editingKey() !== null)
    onCleanup(() => deregister?.())
  })

  const startEditing = (item: T, startOpts?: StartInlineRenameOptions): boolean => {
    if (!opts.canRename(item))
      return false
    const key = opts.keyOf(item)
    if (untrack(editingKey) === key)
      return true
    openWithSyncFocus = Boolean(startOpts?.focusSync)
    setEditingValue(opts.labelOf(item))
    setRenameHeldCaret(false)
    setEditingKey(key)
    // Solid inserts the mounted `<input>` synchronously during `setEditingKey`
    // when outside a batch, so focusing here runs inside the tap/click gesture
    // and raises the on-screen keyboard on mobile WebKit.
    if (openWithSyncFocus && renameInputEl?.isConnected) {
      focusElementForSoftKeyboard(renameInputEl)
      renameInputEl.select()
    }
    return true
  }

  const commitEdit = (item: T) => {
    if (editingKey() !== opts.keyOf(item))
      return
    setEditingKey(null)
    const value = editingValue().trim()
    if (value && value !== opts.labelOf(item))
      opts.onCommit(item, value)
  }

  const cancelEdit = () => {
    setEditingKey(null)
  }

  const bindInput = (el: HTMLInputElement) => {
    renameInputEl = el
    const syncFocus = openWithSyncFocus
    const frame = requestAnimationFrame(() => {
      if (!el.isConnected)
        return
      if (!syncFocus || document.activeElement !== el) {
        el.focus()
        el.select()
      }
    })
    onCleanup(() => {
      cancelAnimationFrame(frame)
      if (renameInputEl === el)
        renameInputEl = undefined
    })
  }

  const onInputFocus = () => {
    setRenameHeldCaret(true)
  }

  createEffect(() => {
    const key = editingKey()
    if (key === null)
      return
    if (!opts.lookup(key)) {
      setEditingKey(null)
      return
    }
    const leaveIfOutside = (event: Event): void => {
      const target = event.target
      if (renameInputEl && target instanceof Node && renameInputEl.contains(target))
        return
      if (event.type === 'focusin' && !renameHeldCaret())
        return
      const item = untrack(() => {
        const currentKey = editingKey()
        return currentKey === null
          ? undefined
          : opts.lookup(currentKey)
      })
      if (item)
        commitEdit(item)
      else
        cancelEdit()
    }
    document.addEventListener('pointerdown', leaveIfOutside, true)
    document.addEventListener('focusin', leaveIfOutside, true)
    onCleanup(() => {
      document.removeEventListener('pointerdown', leaveIfOutside, true)
      document.removeEventListener('focusin', leaveIfOutside, true)
    })
  })

  return {
    editingKey,
    editingValue,
    setEditingValue,
    canRename: opts.canRename,
    startEditing,
    commitEdit,
    cancelEdit,
    bindInput,
    onInputFocus,
  }
}
