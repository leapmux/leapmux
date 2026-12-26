/** A part of two texts: in both, only in the old one, or only in the new one. */
export interface TextPiece {
  kind: 'same' | 'old' | 'new'
  text: string
}

/** How many words stand before the change, so that a short box shows the change itself. */
const WORDS_BEFORE_CHANGE = 4

function words(text: string): string[] {
  return text.trim().match(/\S+\s*/g) ?? []
}

/** How many words are the same from one end. The white space between them does not count. */
function sameWords(a: readonly string[], b: readonly string[]): number {
  let count = 0
  while (count < Math.min(a.length, b.length) && a[count]!.trimEnd() === b[count]!.trimEnd())
    count++
  return count
}

/**
 * What changes between two texts, as one passage: the words from the first changed one to the last one. An agent
 * replaces a passage or adds one, so the passage is short. The package `diff` finds more, and it stays out of the main
 * bundle.
 */
export function textChange(before: string, after: string): TextPiece[] {
  const [old, next] = [words(before), words(after)]
  const start = sameWords(old, next)
  const end = sameWords(old.slice(start).reverse(), next.slice(start).reverse())
  const pieces: TextPiece[] = [
    { kind: 'same', text: next.slice(0, start).join('') },
    { kind: 'old', text: old.slice(start, old.length - end).join('') },
    { kind: 'new', text: next.slice(start, next.length - end).join('') },
    { kind: 'same', text: next.slice(next.length - end).join('') },
  ]
  const shown = pieces.filter(({ text }) => text !== '')
  return shown.map(({ kind, text }, i) => ({
    kind,
    // The last word of a text has no space after it, and the other text can follow here.
    text: i < shown.length - 1 && !/\s$/.test(text)
      ? `${text} `
      : text,
  }))
}

/** The same pieces without the long start that both texts share. */
export function fromChange(pieces: readonly TextPiece[]): readonly TextPiece[] {
  const [first, ...rest] = pieces
  if (!first || rest.length === 0 || first.kind !== 'same')
    return pieces
  const shared = first.text.match(/\S+\s*/g) ?? []
  return shared.length <= WORDS_BEFORE_CHANGE
    ? pieces
    : [{ kind: 'same', text: `… ${shared.slice(-WORDS_BEFORE_CHANGE).join('')}` }, ...rest]
}
