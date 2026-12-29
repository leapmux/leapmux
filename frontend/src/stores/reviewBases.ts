import type { RepoKey } from './repoGit'
import { createAccountScopedSignal } from '~/lib/accountScopedSignal'
import { KEY_REVIEW_BASES } from '~/lib/browserStorage'
import { isObject } from '~/lib/jsonPick'

export type ReviewBases = Readonly<Record<RepoKey, string>>

const NO_BASES: ReviewBases = {}

/**
 * The base branch that the user chose for the review of a checkout, as a full ref, or `''` for the
 * default base. A checkout without a choice has no entry, and the Worker then uses the default base
 * also. The difference matters to a file tab, which keeps the base of its opening until this browser
 * has a choice. The choice stays in this browser: a ref identifies a branch of the user, so the Hub never
 * gets it.
 */
const bases = createAccountScopedSignal<ReviewBases>(NO_BASES, {
  storageKey: KEY_REVIEW_BASES,
  decode: raw => isObject(raw)
    ? Object.fromEntries(Object.entries(raw).filter(([, ref]) => typeof ref === 'string')) as ReviewBases
    : NO_BASES,
})

/** Every choice, by checkout. Reactive. */
export function reviewBases(): ReviewBases {
  return bases.get()
}

/** The base for the review of a checkout, or `''` for the default base. Reactive. */
export function reviewBaseOf(key: RepoKey): string {
  return reviewBases()[key] ?? ''
}

/**
 * The base for a file tab of a checkout: the choice of this browser, or else the base that the tab
 * was opened with. An undefined answer means the default base. Reactive.
 */
export function fileTabBaseOf(key: RepoKey | undefined, openedWith: string | undefined): string | undefined {
  const chosen = key === undefined
    ? undefined
    : reviewBases()[key]
  return (chosen ?? openedWith) || undefined
}

/** Choose the base of a checkout. `''` goes back to the default base. */
export function setReviewBase(key: RepoKey, ref: string): void {
  bases.set(current => current[key] === ref
    ? current
    : { ...current, [key]: ref })
}

/** Drop the copy in memory and read the storage again. FOR TESTS ONLY. */
export function resetReviewBases(): void {
  bases.reset()
}
