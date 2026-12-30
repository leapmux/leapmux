/**
 * Lexicographic ranking for ordered items.
 * Port of backend/internal/util/lexorank/lexorank.go.
 */

const MIN_CHAR = 'a'
const MAX_CHAR = 'z'
const MID_CHAR = 'n'

/**
 * Reports whether `rank` is a rank that this module can generate: one or more
 * letters from `a` to `z`, where the last letter is not `a`. No rank fits
 * between a rank and the same rank followed by `a`, so a final `a` leaves no
 * space for an insertion.
 */
export function isValidRank(rank: string): boolean {
  return /^[a-z]*[b-z]$/.test(rank)
}

/** Returns an initial rank suitable for the first item. */
export function first(): string {
  return MID_CHAR
}

/** Returns a rank that sorts after s. */
export function after(s: string): string {
  if (!s)
    return first()
  let i = s.length - 1
  while (i >= 0 && s[i] === MAX_CHAR)
    i--
  if (i < 0)
    return `${s}aaab`
  const letter = s[i]!
  if (letter < MIN_CHAR || letter >= MAX_CHAR)
    return s + MID_CHAR
  const next = s.slice(0, i) + String.fromCharCode(s.charCodeAt(i) + 1)
  // A nonempty suffix must end in b to leave room for insertion.
  return i === s.length - 1 ? next : `${next}${'a'.repeat(s.length - i - 2)}b`
}

/**
 * Returns a rank between a and b.
 * If a is empty, returns a rank before b.
 * If b is empty, returns a rank after a.
 * If both are empty, returns first().
 */
export function mid(a: string, b: string): string {
  if (!a && !b)
    return first()
  if (!a)
    return before(b)
  if (!b)
    return after(a)
  return between(a, b)
}

/**
 * Returns a LexoRank position that appends past every item in `items`.
 *
 * `mid(last, '')` and `mid('', '')` already cover the tail and the
 * empty-list cases, so this is the two-line fold three workspace call sites
 * each wrote out. A hardcoded position would collide instead: every append
 * would land on the same rank, and the SQL planner would then shuffle the
 * tied rows on each page refresh.
 */
export function appendPosition(items: readonly { position: string }[]): string {
  const lastItem = items.at(-1)
  return lastItem
    ? mid(lastItem.position, '')
    : mid('', '')
}

/**
 * Returns a LexoRank position for inserting a new item at index `insertIdx`
 * within an ordered list of items that each carry an optional `position`.
 * Reads the previous and next neighbours' positions and folds them through
 * `mid`, which handles all four edge cases (head, tail, between, empty list)
 * via the documented semantics of `mid('', x)` / `mid(x, '')` / `mid('', '')`.
 *
 * Centralises the "compute LexoRank for an insertion point" pattern used by
 * tab reorder + cross-tile drop so the two call sites stay consistent.
 */
export function positionAtInsertIdx(
  items: readonly { position?: string }[],
  insertIdx: number,
): string {
  const prevPos = insertIdx > 0
    ? items[insertIdx - 1]?.position ?? ''
    : ''
  const nextPos = insertIdx < items.length
    ? items[insertIdx]?.position ?? ''
    : ''
  return mid(prevPos, nextPos)
}

function before(s: string): string {
  if (!s)
    return first()
  const last = s.charCodeAt(s.length - 1)
  const minCode = MIN_CHAR.charCodeAt(0)
  if (last > minCode + 1) {
    const midCode = Math.floor((minCode + last) / 2)
    return s.slice(0, -1) + String.fromCharCode(midCode)
  }
  return s.slice(0, -1) + MIN_CHAR + MID_CHAR
}

/**
 * A rank between `a` and `b`, where `a < b`.
 *
 * A descending pair is normalized rather than trusted. The midpoint test below
 * subtracts one character code from another; for two adjacent characters a
 * descending pair answers a rank EQUAL to `b`, which collides with the row `b`
 * names. The Go original computes the same subtraction on a `byte`, where a
 * descending pair wraps instead — so the two implementations disagreed as well.
 */
function between(a: string, b: string): string {
  if (a >= b)
    [a, b] = [b, a]
  const maxLen = Math.max(a.length, b.length)
  const pa = padRight(a, maxLen)
  const pb = padRight(b, maxLen)

  for (let i = 0; i < maxLen; i++) {
    const ca = pa.charCodeAt(i)
    const cb = pb.charCodeAt(i)

    if (ca === cb)
      continue

    if (cb - ca > 1) {
      const midCode = Math.floor((ca + cb) / 2)
      return pa.slice(0, i) + String.fromCharCode(midCode)
    }

    // The differing letter already keeps the result below b. A suffix
    // starting with z cannot advance toward z, so extend a directly.
    const rest = trimTrailing(pa.slice(i + 1), MIN_CHAR)
    if (rest >= MAX_CHAR)
      return a + MID_CHAR
    const suffix = between(rest, MAX_CHAR)
    return pa.slice(0, i + 1) + suffix
  }

  // Strings are equal - append midChar
  return a + MID_CHAR
}

function padRight(s: string, length: number): string {
  while (s.length < length)
    s += MIN_CHAR
  return s
}

function trimTrailing(s: string, c: string): string {
  let end = s.length
  while (end > 0 && s[end - 1] === c)
    end--
  return s.slice(0, end)
}

/** Reserve at least one gap between consecutive ranks, as the Hub does. */
export function spaced(count: number): string[] {
  if (!Number.isSafeInteger(count) || count <= 0)
    throw new RangeError('A positive item count is required.')
  let width = 1
  let capacity = 26
  while (capacity < 2 * (count + 1)) {
    capacity *= 26
    width++
  }
  const step = Math.floor(capacity / (count + 1))
  return Array.from({ length: count }, (_, i) => {
    let value = (i + 1) * step
    let rank = MID_CHAR
    for (let j = 0; j < width; j++) {
      rank = String.fromCharCode(MIN_CHAR.charCodeAt(0) + value % 26) + rank
      value = Math.floor(value / 26)
    }
    return rank
  })
}

export function insertAt(positions: readonly string[], index: number) {
  if (!Number.isInteger(index) || index < 0 || index > positions.length)
    throw new RangeError('The insertion index is outside the list.')
  const lower = positions[index - 1] ?? ''
  const upper = positions[index] ?? ''
  const rank = mid(lower, upper)
  if (isValidRank(rank) && lower < rank && (index === positions.length || rank < upper))
    return { rank, respaced: [] as string[] }
  const respaced = spaced(positions.length + 1)
  return { rank: respaced.splice(index, 1)[0]!, respaced }
}
