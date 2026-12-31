/**
 * Where the messages of `Toast.tsx` stand. While a modal dialog is open, the browser makes everything outside of it
 * inert, also a message above it, so its **Undo** would take no click. So the messages move into the innermost open
 * dialog, and back when it closes.
 */

/** The open modal dialogs. The last one opened last. */
const dialogs: HTMLDialogElement[] = []

/** Move the messages to where the user can click them. Oat makes one box for each corner and keeps it, so it moves only while it is in the document. */
export function placeToasts(): void {
  const host = dialogs.at(-1) ?? document.body
  for (const box of document.querySelectorAll<HTMLElement>('.toast-container')) {
    if (box.parentElement === host)
      continue
    const isShown = box.matches(':popover-open')
    host.append(box)
    // A popover that leaves the document closes, also for a move.
    if (isShown)
      box.showPopover()
  }
}

/** Return the most recently opened modal dialog tracked in the toast layer, if any. */
export function topmostModalDialog(): HTMLDialogElement | undefined {
  return dialogs.at(-1)
}

/** Let the messages stand in a modal dialog that just opened. Call the result before the dialog leaves the document. */
export function hostToasts(dialog: HTMLDialogElement): () => void {
  dialogs.push(dialog)
  placeToasts()
  return () => {
    dialogs.splice(dialogs.indexOf(dialog), 1)
    placeToasts()
  }
}
