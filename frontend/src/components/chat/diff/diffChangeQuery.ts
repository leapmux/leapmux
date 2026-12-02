import { PIERRE_DIFFS_TAG_NAME } from '~/lib/pierreConstants'

const PIERRE_CHANGE_LINE_SELECTOR
  = '[data-line][data-line-type="change-addition"], [data-line][data-line-type="change-deletion"]'

/**
 * Parse Pierre's split visual row index (the second field of
 * `data-line-index="<unified>,<split>"`), or return undefined when it is
 * absent or malformed.
 */
function parseSplitLineIndex(el: HTMLElement): number | undefined {
  const raw = el.getAttribute('data-line-index')
  if (raw === null)
    return undefined
  const comma = raw.indexOf(',')
  if (comma === -1)
    return undefined
  const splitPart = raw.slice(comma + 1).trim()
  if (splitPart === '')
    return undefined
  const parsed = Number(splitPart)
  return Number.isInteger(parsed) && parsed >= 0
    ? parsed
    : undefined
}

/**
 * Merge Pierre's deletion-column and addition-column change lines in O(n) by
 * split visual row index so callers receive changes in top-to-bottom visual
 * order instead of column-major DOM order. Returns undefined when any line
 * omits a valid `data-line-index`, so the caller falls back to DOM order.
 */
function mergeSplitChangeElements(
  deletions: HTMLElement[],
  additions: HTMLElement[],
): HTMLElement[] | undefined {
  if (deletions.length === 0)
    return additions
  if (additions.length === 0)
    return deletions

  const deletionIndices: number[] = []
  for (const el of deletions) {
    const idx = parseSplitLineIndex(el)
    if (idx === undefined)
      return undefined
    deletionIndices.push(idx)
  }

  const additionIndices: number[] = []
  for (const el of additions) {
    const idx = parseSplitLineIndex(el)
    if (idx === undefined)
      return undefined
    additionIndices.push(idx)
  }

  const merged: HTMLElement[] = []
  let di = 0
  let ai = 0
  while (di < deletions.length && ai < additions.length) {
    if (deletionIndices[di]! <= additionIndices[ai]!) {
      merged.push(deletions[di]!)
      di += 1
    }
    else {
      merged.push(additions[ai]!)
      ai += 1
    }
  }
  while (di < deletions.length) {
    merged.push(deletions[di]!)
    di += 1
  }
  while (ai < additions.length) {
    merged.push(additions[ai]!)
    ai += 1
  }
  return merged
}

/**
 * Collect changed diff line elements inside `container` in top-to-bottom visual
 * order, inspecting open `<diffs-container>` Shadow DOMs and falling back to
 * plain light-DOM `[data-plain-diff-change]` rows when WASM is unavailable or
 * loading.
 */
export function queryDiffChangeElements(container: HTMLElement): HTMLElement[] {
  const results: HTMLElement[] = []
  const collectFromHost = (host: Element): void => {
    const shadow = host.shadowRoot
    if (shadow === null)
      return
    const splitPre = shadow.querySelector('pre[data-diff-type="split"]')
    if (splitPre !== null) {
      const deletionsCode = splitPre.querySelector('code[data-deletions]')
      const additionsCode = splitPre.querySelector('code[data-additions]')
      if (deletionsCode !== null || additionsCode !== null) {
        const deletions = deletionsCode !== null
          ? Array.from(deletionsCode.querySelectorAll<HTMLElement>(PIERRE_CHANGE_LINE_SELECTOR))
          : []
        const additions = additionsCode !== null
          ? Array.from(additionsCode.querySelectorAll<HTMLElement>(PIERRE_CHANGE_LINE_SELECTOR))
          : []
        const merged = mergeSplitChangeElements(deletions, additions)
        if (merged !== undefined) {
          for (const el of merged)
            results.push(el)
          return
        }
      }
    }
    for (const el of Array.from(shadow.querySelectorAll<HTMLElement>(PIERRE_CHANGE_LINE_SELECTOR)))
      results.push(el)
  }

  if (container.tagName.toLowerCase() === PIERRE_DIFFS_TAG_NAME)
    collectFromHost(container)
  for (const host of Array.from(container.querySelectorAll(PIERRE_DIFFS_TAG_NAME)))
    collectFromHost(host)

  if (results.length > 0)
    return results
  return Array.from(container.querySelectorAll<HTMLElement>('[data-plain-diff-change]'))
}
