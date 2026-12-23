import type { Nodes, Root } from 'mdast'
import { $remark } from '@milkdown/utils'
import { isBareUrl, isRenderedTag } from '~/lib/markdownEscapes'

/**
 * Reads into the editor as text what the user typed as text:
 *
 * - A bare URL. As a link, it would keep its old address when the user edits the visible
 *   one, and the agent would receive both.
 * - A tag that the chat shows as text, such as the `<T>` of `Vec<T>`. Milkdown makes one
 *   unit of each tag, which the caret cannot enter.
 *
 * `exportEditorDocument` writes both without an escape, and a draft cannot escape a URL,
 * because the parser makes a link of an escaped one too.
 */
export const readAsTypedPlugin = $remark('readAsTyped', () => () => (tree, file) => {
  const source = String(file)
  const visit = (node: Nodes): void => {
    if (!('children' in node))
      return
    node.children.forEach((child, index) => {
      const text = child.type === 'html' && !isRenderedTag(child.value, source)
        ? child.value
        : child.type === 'link' && child.children.length === 1 && child.children[0]!.type === 'text' && isBareUrl(child.url, child.children[0]!.value)
          ? child.children[0]!.value
          : undefined
      if (text === undefined)
        visit(child)
      else
        node.children[index] = { type: 'text', value: text }
    })
  }
  visit(tree as Root)
})
