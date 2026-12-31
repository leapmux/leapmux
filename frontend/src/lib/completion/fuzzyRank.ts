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
  if (target.length === 0 || q.length > target.length)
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

  // Fast exact & prefix checks.
  if (tNorm === qNorm) {
    return {
      score: 10000 - target.length,
      indices: Array.from({ length: q.length }, (_, i) => i),
    }
  }
  if (tNorm.startsWith(qNorm)) {
    return {
      score: 5000 - target.length,
      indices: Array.from({ length: q.length }, (_, i) => i),
    }
  }

  // Contiguous substring match check (boosts boundary-aligned substrings).
  const subIdx = tNorm.indexOf(qNorm)
  if (subIdx >= 0) {
    const atBoundary = subIdx === 0 || WORD_BOUNDARY_RE.test(target[subIdx - 1]!) || (isUpper(target[subIdx]!) && !isUpper(target[subIdx - 1]!))
    const base = atBoundary ? 3200 : 2000
    return {
      score: base - subIdx * 4 - target.length,
      indices: Array.from({ length: q.length }, (_, i) => subIdx + i),
    }
  }

  // Greedy boundary-preferring subsequence match.
  const indices: number[] = []
  let qi = 0
  let score = 0
  let prevIdx = -1

  for (let ti = 0; ti < tNorm.length && qi < qNorm.length; ti++) {
    if (tNorm[ti] !== qNorm[qi])
      continue

    // Prefer an upcoming word-boundary match of the same character if one exists
    // and still leaves enough remaining characters for the rest of the query.
    let chosen = ti
    const isCurrentBoundary = ti === 0 || WORD_BOUNDARY_RE.test(target[ti - 1]!) || (isUpper(target[ti]!) && !isUpper(target[ti - 1]!))
    if (!isCurrentBoundary && prevIdx !== ti - 1) {
      const maxLookahead = tNorm.length - (qNorm.length - qi)
      for (let look = ti + 1; look <= maxLookahead; look++) {
        if (tNorm[look] === qNorm[qi]) {
          const boundary = WORD_BOUNDARY_RE.test(target[look - 1]!) || (isUpper(target[look]!) && !isUpper(target[look - 1]!))
          if (boundary) {
            chosen = look
            break
          }
        }
      }
    }

    indices.push(chosen)
    if (chosen === 0) {
      score += 40
    }
    else if (prevIdx === chosen - 1) {
      score += 35
    }
    else if (WORD_BOUNDARY_RE.test(target[chosen - 1]!) || (isUpper(target[chosen]!) && !isUpper(target[chosen - 1]!))) {
      score += 30
    }
    else {
      score += 10
    }
    if (prevIdx >= 0) {
      score -= Math.min(20, (chosen - prevIdx - 1) * 2)
    }
    prevIdx = chosen
    ti = chosen
    qi++
  }

  if (qi < qNorm.length)
    return null

  score += 500 - target.length
  return { score, indices }
}
