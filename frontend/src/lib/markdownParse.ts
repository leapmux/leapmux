import remarkGfm from 'remark-gfm'
import remarkParse from 'remark-parse'
import { unified } from 'unified'
import { remarkCjkFormats, STRIKETHROUGH_OPTIONS } from './remarkCjkFormats'

/**
 * The Markdown parser that the render pipeline and every other reader of Markdown share.
 * Keeping parse config in one place makes "can't drift from render behavior" structural
 * rather than by convention. The composer has its own parser, which Milkdown builds, and
 * `editorSetup.ts` gives it the same rules.
 */
export function createMarkdownParser() {
  return unified()
    .use(remarkParse)
    .use(remarkGfm, STRIKETHROUGH_OPTIONS)
    .use(remarkCjkFormats)
}
