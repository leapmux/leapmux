/** Search for the words of a query, in any order and without regard to case. */

/** Split a query into its words, in lower case. */
export function searchWords(query: string): string[] {
  return query.trim().toLowerCase().split(/\s+/).filter(Boolean)
}

/** Whether each word is in one of the texts. An empty query is in every text. */
export function matchesWords(words: readonly string[], ...texts: readonly (string | undefined)[]): boolean {
  const haystacks = texts.filter(text => text !== undefined).map(text => text.toLowerCase())
  return words.every(word => haystacks.some(text => text.includes(word)))
}

/** A piece of a text, and whether the query matched it. */
export interface MatchedPiece {
  text: string
  matched: boolean
}

/** Split a text at the parts that a query matches: the whole query when the text has it, or else each of its words. */
export function matchedPieces(text: string, query: string): MatchedPiece[] {
  const lower = text.toLowerCase()
  const phrase = query.trim().toLowerCase()
  const terms = phrase && lower.includes(phrase)
    ? [phrase]
    : searchWords(query)
  const ranges = terms
    .map(term => ({
      start: lower.indexOf(term),
      length: term.length,
    }))
    .filter(({ start }) => start >= 0)
    .sort((a, b) => a.start - b.start)
  const pieces: MatchedPiece[] = []
  let end = 0
  for (const { start, length } of ranges) {
    if (start > end) {
      pieces.push({
        text: text.slice(end, start),
        matched: false,
      })
    }
    // Two words can share letters, so the second one adds only its rest.
    const from = Math.max(start, end)
    const to = Math.max(end, start + length)
    const last = pieces.at(-1)
    if (last?.matched) {
      last.text += text.slice(from, to)
    }
    else if (to > from) {
      pieces.push({
        text: text.slice(from, to),
        matched: true,
      })
    }
    end = to
  }
  if (end < text.length) {
    pieces.push({
      text: text.slice(end),
      matched: false,
    })
  }
  return pieces
}
