import { createSignal } from 'solid-js'
import { KEY_COMPLETION_SKIN_TONE, localStorageGet, localStorageSet, onStorageAccountChange } from '~/lib/browserStorage'
import { registerTestResetHook } from '~/lib/testResetHooks'

const [version, refresh] = createSignal(0, { equals: false })
const listeners = new Set<() => void>()

function notifyChange() {
  refresh(0)
  for (const listener of listeners)
    listener()
}

function observeAccount() {
  onStorageAccountChange(notifyChange)
}
observeAccount()
registerTestResetHook(observeAccount, 'afterStorageAccount')

export function skinTone(): number {
  version()
  const tone = localStorageGet<number>(KEY_COMPLETION_SKIN_TONE)
  return typeof tone === 'number' && Number.isInteger(tone) && tone >= 0 && tone <= 5 ? tone : 0
}

export function setSkinTone(tone: number): void {
  const clamped = Number.isFinite(tone) ? Math.max(0, Math.min(5, Math.trunc(tone))) : 0
  if (skinTone() === clamped)
    return
  localStorageSet(KEY_COMPLETION_SKIN_TONE, clamped)
  notifyChange()
}

/** Open shortcode lists also need to replace the text they will insert. */
export function subscribeSkinToneChange(listener: () => void): () => void {
  listeners.add(listener)
  return () => listeners.delete(listener)
}
