/**
 * The blocks and formats of an editor, as `ComposerScenario.outline` writes them.
 *
 * It reads the DOM of the editor, so that the unit tests and the browser tests compare the
 * same thing. The browser tests send this function to the page, so it can use nothing from
 * outside itself.
 */
export function composerOutlineOf(root: Element): string {
  const names: Record<string, string> = {
    BLOCKQUOTE: 'quote',
    STRONG: 'b',
    EM: 'i',
    DEL: 's',
    CODE: 'c',
  }
  const inline = new Set([
    'P',
    'H1',
    'H2',
    'H3',
    'H4',
    'H5',
    'H6',
    'PRE',
    'STRONG',
    'EM',
    'DEL',
    'CODE',
    'A',
  ])
  const outline = (node: Node): string => {
    if (node instanceof Text)
      return node.data.replaceAll('\n', '⏎')
    const element = node as HTMLElement
    if (element.nodeName === 'BR') {
      return element.classList.contains('ProseMirror-trailingBreak')
        ? ''
        : '↵'
    }
    if (element.nodeName === 'IMG' || element.classList.contains('code-lang-label') || element.classList.contains('ProseMirror-widget'))
      return ''
    if (element.nodeName === 'PRE') {
      // The text only: the highlighter splits it into spans, and the label is a widget.
      const code = element.querySelector('code')!.cloneNode(true) as HTMLElement
      code.querySelectorAll('.code-lang-label').forEach(label => label.remove())
      const { language } = element.dataset
      return `pre${language
        ? `[${language}]`
        : ''}(${code.textContent.replaceAll('\n', '⏎')})`
    }
    if (element.nodeName === 'TD' || element.nodeName === 'TH')
      return element.textContent ?? ''
    const children = Array.from(element.childNodes, outline)
    // The body of a table is no block of its own.
    if (element === root || element.nodeName === 'TBODY')
      return children.filter((_, index) => element.childNodes[index]!.nodeType === 1).join('|')
    const detail = element.dataset.itemType === 'task'
      ? element.dataset.checked === 'true'
        ? 'x'
        : ' '
      : ''
    const name = names[element.nodeName] ?? element.nodeName.toLowerCase()
    return `${name}${detail && `[${detail}]`}(${children.join(inline.has(element.nodeName)
      ? ''
      : '|')})`
  }
  return outline(root)
}
