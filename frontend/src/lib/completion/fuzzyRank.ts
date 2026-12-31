export interface FuzzyMatchResult {
  score: number
  /** UTF-16 code unit indices in `target` matched by `query`. */
  indices: number[]
}

const WORD_BOUNDARY_RE = /[\s/_.:-]/

function isUpper(ch: string): boolean {
  return ch >= 'A' && ch <= 'Z'
}

/**
 * Smart-case fuzzy ranker shared by completion sources and Command Palette.
 *
 * Ordering guarantees:
 * exact match > prefix match > word-boundary match > consecutive run > sparse subsequence.
 * Shorter targets break ties ahead of longer targets.
 */
export function fuzzyRank(query: string, target: string): FuzzyMatchResult | null {
  const q = query.trim()
  if (q.length === 0)
    return { score: 0, indices: [] }
  if (target.length === 0)
    return null

  let smartCase = false
  for (let i = 0; i < q.length; i++) {
    if (isUpper(q[i]!)) {
      smartCase = true
      break
    }
  }

  const qNorm = smartCase ? q : q.toLowerCase()
  const tNorm = smartCase ? target : target.toLowerCase()

  if (qNorm.length > tNorm.length)
    return null
  // Some lowercase mappings expand to several UTF-16 units.
  const offsets: number[] = []
  if (target.length !== tNorm.length) {
    let start = 0
    for (const ch of target) {
      const width = ch.toLowerCase().length
      for (let i = 0; i < width; i++)
        offsets.push(start + Math.min(ch.length - 1, i))
      start += ch.length
    }
  }
  const original = (i: number) => offsets[i] ?? i
  const boundary = (i: number) => i === 0 || WORD_BOUNDARY_RE.test(target[i - 1]!) || (isUpper(target[i]!) && !isUpper(target[i - 1]!))
  const sub = tNorm.indexOf(qNorm)
  if (sub >= 0) {
    const start = original(sub)
    const base = tNorm === qNorm ? 10000 : sub === 0 ? 5000 : boundary(start) ? 3200 : 2000
    return {
      score: base - start * 4 - target.length,
      indices: Array.from({ length: qNorm.length }, (_, i) => original(sub + i)),
    }
  }

  // Score the earliest viable subsequence so a later boundary never hides a match.
  const indices: number[] = []
  let qi = 0
  let score = 0
  let prevIdx = -1
  for (let ti = 0; ti < tNorm.length && qi < qNorm.length; ti++) {
    if (tNorm[ti] !== qNorm[qi])
      continue
    const chosen = original(ti)
    indices.push(chosen)
    if (chosen === 0) {
      score += 40
    }
    else if (prevIdx === chosen - 1) {
      score += 35
    }
    else if (boundary(chosen)) {
      score += 30
    }
    else {
      score += 10
    }
    if (prevIdx >= 0) {
      score -= Math.min(20, (chosen - prevIdx - 1) * 2)
    }
    prevIdx = chosen
    qi++
  }

  if (qi < qNorm.length)
    return null

  score += 500 - target.length
  return { score, indices }
}
