/** What the section gives to the buttons of one entry, so that each button of each kind has the same guards. */
export interface AttentionRow {
  /** The button whose action is on its way, and that shows a circle. Every button of the entry is off then. */
  pressed: () => string | undefined
  /** The entries just moved, so a click can hit an entry that the user did not mean. */
  settling: () => boolean
  /**
   * Run the action of the button `id`, and keep the keyboard focus in the queue when the entry leaves. It returns
   * `undefined`, and runs nothing, while another action of the entry runs or while the entries settle.
   */
  run: <T>(button: HTMLButtonElement, id: string, action: () => Promise<T>) => Promise<T> | undefined
  /** Open a dialog of the entry. The keyboard focus stays in the queue when the entry left at its end. */
  review: (button: HTMLButtonElement, open: () => Promise<void>) => void
  /** The text or a button of the entry changed, so each button waits a moment again. */
  settle: () => void
}
