import type { Handle, Options } from 'mdast-util-to-markdown'
import type { Processor } from 'unified'
import { defaultHandlers } from 'mdast-util-to-markdown'
import { cjkFriendlyAttention } from 'mdast-util-to-markdown-cjk-friendly/phrasing'
import { cjkFriendlyExtension } from 'micromark-extension-cjk-friendly'
import { gfmStrikethroughCjkFriendly } from 'micromark-extension-cjk-friendly-gfm-strikethrough'

/**
 * Only `~~` strikes a text through. GFM also lets a single `~` do it, but people write that
 * one for a range and for a home directory: `3~5분, 약 10~15분` and `-v ~/a:~/b`.
 *
 * Give it to `remarkGfm` too. Where the rule below declines a `~`, the parser asks the one
 * of `remarkGfm`.
 */
export const STRIKETHROUGH_OPTIONS = { singleTilde: false } as const

/** Writes nothing. Each handler of the library first turns the rules on, and it has no call for that alone. */
const turnRulesOn = cjkFriendlyAttention(Object.assign((() => '') as Handle, {
  attention: defaultHandlers.strong.attention,
}))

/**
 * Lets `**`, `*`, and `~~` close between a sign and a Chinese, Japanese, or Korean letter,
 * as in `**굵게(bold)**은`. CommonMark expects a space there, and these scripts write none, so
 * it shows the asterisks. Every other text reads as CommonMark says. That includes an emoji,
 * which is a sign: micromark alone takes `🎉` for a letter, although it takes `✅` for a sign.
 *
 * It works in both directions: a serializer writes the letter as `&#xC740;` without it.
 *
 * Add it after `remarkGfm`, and after the presets of Milkdown. The packages
 * `remark-cjk-friendly` and `remarkCjkFriendlyPlugin` of Milkdown apply the same rules but
 * do not work here. The first one replaces the handler that writes the `[ ]` of a task, and
 * the second one fails on an empty table cell and does not cover `~~`.
 */
export function remarkCjkFormats(this: Processor): void {
  // oxlint-disable-next-line oxc/no-this-in-exported-function -- `unified` calls a plugin with its processor as `this`
  const data = this.data()
  const parsers = data.micromarkExtensions ??= []
  parsers.push(cjkFriendlyExtension(), gfmStrikethroughCjkFriendly(STRIKETHROUGH_OPTIONS))
  const serializers = data.toMarkdownExtensions ??= []
  const writeRoot = findRootHandler(serializers) ?? defaultHandlers.root
  serializers.push({
    handlers: {
      // The handlers of the document are complete when its root is written. So each format
      // keeps the handler that another plugin gave it, such as the one that keeps `_`.
      root: (node, parent, state, info) => {
        for (const type of ['strong', 'emphasis', 'delete'] as const)
          state.handlers[type] = cjkFriendlyAttention(state.handlers[type]!)
        turnRulesOn(node, parent, state, info)
        const { containerPhrasing } = state
        // The library reads `children`, which Milkdown leaves out of an empty table cell.
        state.containerPhrasing = (parent, info) => parent.children
          ? containerPhrasing(parent, info)
          : ''
        return writeRoot(node, parent, state, info)
      },
    },
  })
}

/** The handler of a list of extensions for the root. A later extension wins, and an extension wins over the ones in it. */
function findRootHandler(extensions: readonly Options[]): Handle | undefined {
  return extensions.reduce<Handle | undefined>(
    (found, extension) => extension.handlers?.root ?? findRootHandler(extension.extensions ?? []) ?? found,
    undefined,
  )
}
