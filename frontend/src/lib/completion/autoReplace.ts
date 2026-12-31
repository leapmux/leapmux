import type { CompletionConfig } from './types'
import { completionTargetKey } from './controller'
import { resolveExactVisibleEntitySync } from './sources/characterSource'
import { resolveExactEmojiShortcodeSync } from './sources/emojiSource'
import { detectClosingAutoReplace } from './triggers'
import { loadEmojiDataset, loadEntityDataset, peekEmojiDataset, peekEntityDataset } from './unicodeLoader'

interface Replacement {
  from: number
  to: number
  raw: string
  replaced: string
  target: string
}

/** Both editors can apply a loaded shortcode immediately. On a cold load the
 * editor inserts the delimiter first, so the adapter must check the range again. */
export function createAutoReplace(
  config: () => CompletionConfig | undefined,
  enabled: () => boolean,
  skinTone: () => number,
) {
  let version = 0
  let revert: Replacement | undefined

  function cancel() {
    version++
    revert = undefined
  }

  function updateCaret(caret: number | null) {
    if (revert && caret !== revert.to)
      revert = undefined
  }

  function replace(
    before: string,
    blockStart: number,
    apply: (from: number, raw: string, replacement: string, deferred: boolean) => boolean,
  ): boolean {
    cancel()
    const current = config()
    if (!current || current.active?.() === false || !enabled())
      return false
    const match = detectClosingAutoReplace(before, {
      enableEmoji: current.triggers.includes('emoji'),
      enableEntity: current.triggers.includes('character'),
    })
    if (!match)
      return false

    const target = completionTargetKey(current.getTarget())
    const from = blockStart + match.from
    const emoji = match.kind === 'emoji'
    const commit = (deferred: boolean) => {
      const replaced = emoji ? resolveExactEmojiShortcodeSync(match.token, skinTone()) : resolveExactVisibleEntitySync(match.token)
      if (!replaced || !apply(from, match.raw, replaced, deferred))
        return false
      // ProseMirror dispatches a view update synchronously. Record the
      // reversal after that update has installed the new selection.
      revert = { from, to: from + replaced.length, raw: match.raw, replaced, target }
      return true
    }
    if (emoji ? peekEmojiDataset() : peekEntityDataset())
      return commit(false)

    const request = version
    const load = emoji ? loadEmojiDataset() : loadEntityDataset()
    void load.then(() => {
      const next = config()
      if (version === request && next && next.active?.() !== false && enabled()
        && next.triggers.includes(emoji ? 'emoji' : 'character') && completionTargetKey(next.getTarget()) === target) {
        commit(true)
      }
    }, () => {
      // Leave the literal shortcode in the editor if the chunk is unavailable.
    })
    return false
  }

  function backspace(event: KeyboardEvent, caret: number | null, read: (from: number, to: number) => string) {
    if (!revert || event.key !== 'Backspace' || event.metaKey || event.ctrlKey || event.altKey || event.shiftKey)
      return
    const previous = revert
    cancel()
    const current = config()
    if (caret !== previous.to || !current || current.active?.() === false || !enabled()
      || completionTargetKey(current.getTarget()) !== previous.target || read(previous.from, previous.to) !== previous.replaced) {
      return
    }
    event.preventDefault()
    event.stopPropagation()
    return previous
  }

  return { cancel, updateCaret, replace, backspace }
}
