/** The text with a full stop at its end, unless it already ends a sentence. */
export function asSentence(text: string): string {
  return /[.!?]$/.test(text)
    ? text
    : `${text}.`
}
