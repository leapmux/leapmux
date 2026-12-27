/** One line of a Markdown excerpt, without its markup. */
export interface PreviewLine {
  text: string
  heading: boolean
}

/** Remove the inline markup of one line. An excerpt needs readable words and not an exact rendering. */
function plainInline(text: string): string {
  return text
    .replace(/!\[([^\]]*)\]\([^)]*\)/gu, '$1')
    .replace(/\[([^\]]*)\]\([^)]*\)/gu, '$1')
    .replace(/(\*\*|__|~~|`)/gu, '')
    .trim()
}

/** The first readable lines of a Markdown document. */
export function markdownPreviewLines(text: string, maximum: number): PreviewLine[] {
  const lines: PreviewLine[] = []
  for (const raw of text.split(/\r?\n/u)) {
    if (lines.length === maximum)
      break
    const line = raw.trim()
    // A fence, a rule and the line below a table header show nothing by themselves.
    if (!line || /^(?:`{3,}|~{3,})/u.test(line) || /^[-*_|: ]+$/u.test(line))
      continue
    const heading = /^#{1,6}\s+/u.exec(line)
    const content = heading
      ? line.slice(heading[0].length)
      : line.replace(/^[-*+]\s+(?:\[[ x]\]\s+)?/iu, '• ').replace(/^>\s*/u, '')
    const plain = plainInline(content)
    if (plain)
      lines.push({ text: plain, heading: heading !== null })
  }
  return lines
}

/** The first rows of the first table in a Markdown document. The first row is the header. */
export function markdownTableRows(text: string, maximum: number): string[][] {
  const rows: string[][] = []
  for (const raw of text.split(/\r?\n/u)) {
    const line = raw.trim()
    if (!line.includes('|')) {
      if (rows.length > 0)
        break
      continue
    }
    if (/^[-|: ]+$/u.test(line))
      continue
    rows.push(line.replace(/^\||\|$/gu, '').split(/(?<!\\)\|/u).map(cell => plainInline(cell.replaceAll('\\|', '|'))))
    if (rows.length === maximum)
      break
  }
  return rows
}
