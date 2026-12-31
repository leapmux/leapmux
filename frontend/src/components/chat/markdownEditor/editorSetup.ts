import type { Ctx } from '@milkdown/ctx'
import type { Node, NodeType, Schema } from '@milkdown/prose/model'
import type { TrailingDebounced } from '~/lib/debounce'
import type { CodeLangHandlers } from '~/lib/editor/codeLangPlugin'
import type { CompletionProsePluginOptions } from '~/lib/editor/completionPlugin'
import type { Draft, DraftMetadataRecord } from '~/lib/editor/draftPersistence'
import type { PluginRefs } from '~/lib/editor/keyboardPlugins'
import type { LinkClickHandlers } from '~/lib/editor/linkPlugin'
import { defaultValueCtx, Editor, editorViewOptionsCtx, preserveSourceCtx, remarkStringifyOptionsCtx, rootCtx } from '@milkdown/core'
import { clipboard } from '@milkdown/plugin-clipboard'
import { history } from '@milkdown/plugin-history'
import { listener, listenerCtx } from '@milkdown/plugin-listener'
import {
  commonmark,
  createCodeBlockInputRule as milkdownCreateCodeBlockInputRule,
  emphasisStarInputRule as milkdownEmphasisStarInputRule,
  emphasisUnderscoreInputRule as milkdownEmphasisUnderscoreInputRule,
  inlineCodeInputRule as milkdownInlineCodeInputRule,
  insertHrInputRule as milkdownInsertHrInputRule,
  strongInputRule as milkdownStrongInputRule,
} from '@milkdown/preset-commonmark'
import { gfm, strikethroughInputRule as milkdownStrikethroughInputRule, remarkGFMPlugin } from '@milkdown/preset-gfm'
import { Plugin, PluginKey } from '@milkdown/prose/state'
import { $prose, $remark } from '@milkdown/utils'
import { trailingDebounce } from '~/lib/debounce'
import { createCodeHighlightPlugin } from '~/lib/editor/codeHighlightPlugin'
import { createAutoDetectLanguageExtractor, createCodeLangPlugin } from '~/lib/editor/codeLangPlugin'
import { createCodeSpanCaretPlugin } from '~/lib/editor/codeSpanCaretPlugin'
import { createCodeTokenCache } from '~/lib/editor/codeTokenCache'
import { createCompletionProsePlugin } from '~/lib/editor/completionPlugin'
import { exportMarkdown } from '~/lib/editor/documentMarkdown'
import { saveDraft } from '~/lib/editor/draftPersistence'
import { createLinkBoundaryPlugin, createListItemEnterPlugin, createMarkdownPastePlugin, createSelectionWrapPlugin } from '~/lib/editor/inputPlugins'
import { createCodeBlockInputRule, createHeadingAfterHardBreakInputRule, createHrInputRule, createInlineCodeInputRules, createLinkInputRules, createListAfterHardBreakInputRules, createOrderedListWithParenthesisInputRule, createQuoteAfterHardBreakInputRule, createStrikethroughInputRules, createStrongInputRules } from '~/lib/editor/inputRules'
import {
  createBlockBackspacePlugin,
  createBlockEscapePlugin,
  createCodeBlockBackspacePlugin,
  createCodeBlockEnterPlugin,
  createCodeSpanEscapePlugin,
  createFormatResetPlugin,
  createLeaveEscapePlugin,
  createListDeleteFixPlugin,
  createPlaceholderPlugin,
  createSelectAllPlugin,
  createSendOnEnterPlugin,
  createSuppressTextSubstitutionPlugin,
  createTabKeyPlugin,
  createTypedCodeLanguagePlugin,
  createUndoFormatPlugin,
  makeInlineCodeInclusive,
} from '~/lib/editor/keyboardPlugins'
import { createLinkClickPlugin, createLinkShortcutPlugin } from '~/lib/editor/linkPlugin'
import { createMentionChipPlugin, mentionNode } from '~/lib/editor/mentionNode'
import { readAsTypedPlugin } from '~/lib/editor/readAsTyped'
import { tokenizeUncached } from '~/lib/highlightWorkerClient'
import { remarkCjkFormats, STRIKETHROUGH_OPTIONS } from '~/lib/remarkCjkFormats'
import { readDraftFromEditor } from './draftManagement'

/**
 * The node type whose presence as the only block keeps the composer collapsed.
 * Everything else — a code block, blockquote, heading, list, table — renders on
 * more than one line.
 *
 * Resolved from the document's own schema and compared by IDENTITY, not against
 * a string literal. A literal that stops matching fails in the dangerous
 * direction: every test returns false, the box never expands, and the text runs
 * under the overlaid buttons with nothing to say why — which is exactly how the
 * old `hard_break` literal (Milkdown spells it `hardbreak`) disabled Shift+Enter
 * expansion. An absent or renamed type here yields `undefined`, which no node
 * type equals, so the box expands ALWAYS: visible, and safe.
 */
function paragraphType(schema: Schema): NodeType | undefined {
  return schema.nodes.paragraph
}

/**
 * Stats computed from the transaction's new document at `state.apply` time,
 * so layout decisions can read post-transaction state without querying the
 * (still-stale) view.
 */
export interface DocStats {
  /**
   * Whether the document needs the expanded composer layout whatever its text
   * width: it has more than one top-level block, it contains a hard break
   * (Shift+Enter), or its first block is not a plain paragraph (code block,
   * blockquote, heading, list, table).
   */
  multiLine: boolean
  /**
   * The document's plain text, for width measurement. Empty when `multiLine`
   * is true: such a document always expands, so its width is never consulted,
   * and serializing the whole document on every keystroke would be wasted
   * work.
   */
  text: string
}

/**
 * Classify a document for the composer's expand/collapse decision.
 *
 * The cheap structural test runs first and short-circuits, so the
 * full-document serialization happens only for a single-paragraph document —
 * the one case whose text width actually decides the layout.
 */
export function computeDocStats(doc: Node): DocStats {
  const firstChild = doc.firstChild
  if (doc.childCount > 1 || (!!firstChild && firstChild.type !== paragraphType(doc.type.schema)))
    return { multiLine: true, text: '' }
  const text = doc.textBetween(0, doc.content.size)
  // One newline test covers BOTH ways a single paragraph occupies two lines,
  // because the editor sets `white-space: pre-wrap`:
  //
  //   - a hard break (Shift+Enter). Milkdown's `hardbreak` node declares
  //     `leafText: () => '\n'`, and this 2-argument `textBetween` form falls
  //     through to the node spec's own `leafText`, so the break arrives here as
  //     a newline character. A separate walk for the node type would only
  //     re-derive what the schema already states.
  //   - a literal newline typed through an insertText path.
  //
  // Without this the width probe measures one line, and a visibly two-line
  // document stays in the collapsed layout with its second line under the
  // overlaid buttons.
  if (text.includes('\n'))
    return { multiLine: true, text: '' }
  return { multiLine: false, text }
}

/**
 * The code tokens of every editor that `buildEditor` makes in the session. An
 * editor that mounts again, such as the composer after a switch to another tab
 * and back, paints its code blocks from here instead of waiting for the token
 * worker.
 */
const editorCodeTokens = createCodeTokenCache()

/** Makes the composer read a format as the chat does (see `createMarkdownParser`). */
const cjkFormatsPlugin = $remark('cjkFormats', () => remarkCjkFormats)

/** Options for building the Milkdown editor. */
export interface EditorSetupOptions {
  /** The DOM element to mount the editor into. */
  editorRoot: HTMLElement
  /** Initial markdown content for the editor. */
  initialContent: string
  /**
   * Whether `initialContent` is a text for a reader, so that each block that the user does not edit leaves the editor as
   * it came (see `exportEditedSource`). A draft is none: it has escapes that only the editor needs.
   */
  keepSource?: boolean
  /** Whether Escape belongs to the form or the dialog around the editor (see `createLeaveEscapePlugin`). */
  leavesEscape?: boolean
  /** Mutable-ref accessors used by keyboard/placeholder plugins. */
  pluginRefs: PluginRefs
  /** Called when Shift+Tab is pressed. An editor without a plan mode returns nothing. */
  getOnTogglePlanMode: () => (() => void) | undefined
  /** Code-language popover state setters + getters (getters enable toggle-on-reclick). */
  codeLangHandlers: CodeLangHandlers
  /** Link-edit popover state setters + getters (getters enable toggle-on-reclick). */
  linkClickHandlers: LinkClickHandlers
  /** Optional handler invoked when the user activates an inline `leapmux:` mention chip. */
  getOnActivateMention?: () => ((href: string) => void) | undefined
  /** Optional completion plugin configuration; registered FIRST in the `.use(...)` chain. */
  completion?: CompletionProsePluginOptions | undefined
  /**
   * The `id` of the element whose text names this editor.
   *
   * A contenteditable takes no `<label for>`, so a host that shows a caption
   * beside the box has no other way to connect the two -- without it the caret
   * lands in an unnamed editable region and the instruction is never read.
   */
  ariaLabelledBy?: string
  /** Accessible name placed directly on the contenteditable when no external label element exists. */
  ariaLabel?: string
  /** The `id` of the element that describes this editor. */
  ariaDescribedBy?: string
  /** Whether the host refuses the present text. The next transaction shows a change. */
  getInvalid?: () => boolean
  /**
   * Reports the document (called on every document change): its markdown, and
   * -- through the same call -- whether it holds anything. One callback,
   * because the second fact is derived from the first and a site that reported
   * one always owed the other.
   */
  onDocument: (markdown: string) => void
  /**
   * Synchronous callback fired on every ProseMirror document-changing
   * transaction (NOT debounced). Used for layout decisions that must land
   * before the browser paints (e.g. the composer's expand/collapse switch).
   * The Milkdown `markdownUpdated` listener is debounced 200ms, which is too
   * late for pre-paint decisions.
   *
   * Receives the stats of the transaction's new document (`tr.doc`, which is
   * already updated at `state.apply` time), so the callback sees the
   * post-transaction state without querying the view (whose state is stale at
   * this point in the dispatch cycle).
   */
  onDocTransaction?: (docStats: DocStats) => void
  /**
   * The key whose document the editor holds right now, or undefined when that
   * document has no draft.
   *
   * NOT the key that the host's props state. A key swap reads the incoming draft
   * asynchronously, and until the read lands the editor still holds the OUTGOING
   * key's prose. A save under the incoming key in that window would replace the
   * incoming key's saved draft with the outgoing document.
   */
  getDocumentDraftKey: () => string | undefined
  /** Metadata belongs to the document key, including during a key swap. */
  getDraftMetadataRecords?: (key: string) => readonly DraftMetadataRecord[]
  /** Mutable ref holding the debounced draft-save handle (cancellable on cleanup). */
  draftSaveDebounce: { current: TrailingDebounced | undefined }
  /** Called right after the debounced draft save writes to storage. */
  onDraftSaved?: () => void
  /** Runs once for each paste or drop whose `data:` images the editor left out. */
  onImagesLeftOut?: () => void
  /** Getter for the current editor instance. The debounced draft save reads its live document. */
  getEditorInstance: () => Editor | undefined
}

/**
 * Build and create a fully configured Milkdown editor instance.
 *
 * Returns a `Promise<Editor>` that resolves once the editor is mounted.
 */
export function buildEditor(opts: EditorSetupOptions): Promise<Editor> {
  const placeholderPlugin = createPlaceholderPlugin(opts.pluginRefs)
  const selectAllPlugin = createSelectAllPlugin()
  const sendPlugin = createSendOnEnterPlugin(opts.pluginRefs)
  const blockBackspacePlugin = createBlockBackspacePlugin()
  const tabKeyPlugin = createTabKeyPlugin(opts)
  const typedCodeLanguagePlugin = createTypedCodeLanguagePlugin()
  const formatResetPlugin = createFormatResetPlugin()
  const undoFormatPlugin = createUndoFormatPlugin()
  const codeBlockBackspacePlugin = createCodeBlockBackspacePlugin()
  const codeBlockEnterPlugin = createCodeBlockEnterPlugin()
  const blockEscapePlugin = createBlockEscapePlugin()
  const suppressTextSubstitutionPlugin = createSuppressTextSubstitutionPlugin()
  const listItemEnterPlugin = createListItemEnterPlugin(opts.pluginRefs)
  const codeLangPlugin = createCodeLangPlugin(opts.codeLangHandlers)
  const linkClickPlugin = createLinkClickPlugin(opts.linkClickHandlers)
  const linkShortcutPlugin = createLinkShortcutPlugin(opts.linkClickHandlers)
  const listDeleteFixPlugin = createListDeleteFixPlugin()
  const codeSpanEscapePlugin = createCodeSpanEscapePlugin()
  const codeSpanCaretPlugin = createCodeSpanCaretPlugin()
  const markdownPastePlugin = createMarkdownPastePlugin(opts.onImagesLeftOut)
  const linkBoundaryPlugin = createLinkBoundaryPlugin()
  const selectionWrapPlugin = createSelectionWrapPlugin()
  // Synchronous document-change notifier: fires on every doc-changing
  // transaction (NOT debounced, unlike Milkdown's markdownUpdated listener
  // which waits 200ms). The composer's expand/collapse logic needs a pre-paint
  // signal so the layout mode can switch before the browser paints a two-line
  // wrap.
  //
  // It lives in a `view()` hook rather than in a plugin state field's `apply`.
  // ProseMirror treats `apply` as a pure function of the transaction and can
  // call it for a transaction that never reaches the view (any code that
  // previews a transaction with `state.apply` without dispatching it), which
  // would drive the layout from a document the user never sees. `view().update`
  // runs only for a committed state: `EditorView.updateStateInner` calls
  // `updatePluginViews` synchronously, so the callback still lands inside
  // `dispatch` and before the browser paints.
  const createDocTransactionPlugin = opts.onDocTransaction
    ? $prose(() => new Plugin({
        key: new PluginKey('doc-transaction-tick'),
        view: () => ({
          update: (view, prevState) => {
            // Fire only on a document change, matching the previous
            // `tr.docChanged` filter: ProseMirror reuses the doc object when a
            // transaction leaves it alone, so identity is the exact test.
            if (prevState.doc !== view.state.doc)
              opts.onDocTransaction?.(computeDocStats(view.state.doc))
          },
        }),
      }))
    : undefined
  const linkInputRules = createLinkInputRules()
  const codeBlockInputRule = createCodeBlockInputRule()
  const hrInputRule = createHrInputRule()
  const listAfterHardBreakRules = createListAfterHardBreakInputRules()
  const headingAfterHardBreakRule = createHeadingAfterHardBreakInputRule()
  const quoteAfterHardBreakRule = createQuoteAfterHardBreakInputRule()
  const orderedListWithParenthesisRule = createOrderedListWithParenthesisInputRule()
  const strongInputRules = createStrongInputRules()
  const inlineCodeInputRules = createInlineCodeInputRules()
  const strikethroughInputRules = createStrikethroughInputRules()

  const mentionChipPlugin = createMentionChipPlugin(
    opts.getOnActivateMention ? { getOnActivate: opts.getOnActivateMention } : {},
  )

  // Code blocks tokenize in the highlight worker; see createCodeHighlightPlugin.
  const codeHighlightPlugin = $prose(() => createCodeHighlightPlugin({
    languageExtractor: createAutoDetectLanguageExtractor(),
    tokenize: tokenizeUncached,
    tokenCache: editorCodeTokens,
  }))

  const completionProsePlugin = opts.completion
    ? createCompletionProsePlugin(opts.completion)
    : undefined

  let editorBuilder = Editor.make()
    .config((ctx: Ctx) => {
      ctx.set(rootCtx, opts.editorRoot)
      ctx.set(defaultValueCtx, opts.initialContent)
      ctx.set(preserveSourceCtx, opts.keepSource === true)
      makeInlineCodeInclusive(ctx)
      ctx.set(remarkGFMPlugin.options.key, STRIKETHROUGH_OPTIONS)
      ctx.update(remarkStringifyOptionsCtx, options => ({
        ...options,
        // A list keeps the marker that the user typed. This one is for a list that
        // nobody typed.
        bullet: '-' as const,
        handlers: {
          ...options.handlers,
          // The user can type a divider only as `---`. In a list, `- ---` would be a
          // divider and not an item, so the serializer would change the list to `*`.
          thematicBreak: (_node, parent) => parent?.type === 'listItem'
            ? '***'
            : '---',
        },
      }))
      ctx.update(editorViewOptionsCtx, prev => ({
        ...prev,
        attributes: () => ({
          spellcheck: 'false',
          autocorrect: 'off',
          autocapitalize: 'off',
          // On the CONTENTEDITABLE, never on the wrapper. The wrapper is not
          // the editable element, so naming it names nothing: a screen reader
          // announces the region the caret lands in, which is this one.
          ...(opts.ariaLabelledBy
            ? { 'aria-labelledby': opts.ariaLabelledBy }
            : {}),
          ...(opts.ariaLabel
            ? { 'aria-label': opts.ariaLabel }
            : {}),
          // A name counts only on an element with a role.
          ...(opts.ariaLabel || opts.ariaLabelledBy
            ? { 'role': 'textbox', 'aria-multiline': 'true' }
            : {}),
          ...(opts.ariaDescribedBy
            ? { 'aria-describedby': opts.ariaDescribedBy }
            : {}),
          ...(opts.getInvalid?.()
            ? { 'aria-invalid': 'true' }
            : {}),
        }),
      }))
      // The save reads the LIVE document and the LIVE key when it comes due. It
      // never carries a snapshot from the moment that it was scheduled, because
      // the write comes due 700ms after the edit that it reports (200ms for
      // Milkdown's report, then 500ms), and the editor changes in that time. A
      // snapshot written late puts old text back under a key whose draft was
      // just cleared or loaded:
      //   - A send empties the composer and clears the draft, and the late write
      //     restores the text that the send delivered.
      //   - A key swap loads another draft, and the late write replaces it with
      //     the outgoing document.
      // A live read can write only what the editor holds now, under the key that
      // owns it.
      opts.draftSaveDebounce.current = trailingDebounce(() => {
        const draftKey = opts.getDocumentDraftKey()
        const editor = opts.getEditorInstance()
        if (!draftKey || !editor)
          return
        let draft: Draft
        try {
          draft = readDraftFromEditor(editor)
        }
        catch {
          // The editor cannot answer while it is mid-teardown. Its cleanup saves
          // the draft. The write below stays outside this guard, so a write that
          // fails is not hidden.
          return
        }
        saveDraft(draftKey, draft.content, draft.cursor, opts.getDraftMetadataRecords?.(draftKey))
        opts.onDraftSaved?.()
      }, 500)
      ctx.get(listenerCtx).markdownUpdated((context) => {
        opts.onDocument(exportMarkdown(context))
        if (opts.getDocumentDraftKey()) {
          opts.draftSaveDebounce.current?.()
        }
        else {
          // The document has no draft (drafts disabled, or the key cleared): drop
          // any pending save so that it does not write under a stale key.
          opts.draftSaveDebounce.current?.cancel()
        }
      })
    })
  if (completionProsePlugin)
    editorBuilder = editorBuilder.use(completionProsePlugin)

  const editor = editorBuilder
    .use(selectAllPlugin)
    .use(undoFormatPlugin)
    .use(selectionWrapPlugin)
    // Before the table plugin of the GFM preset, which also handles the arrow keys.
    .use(blockEscapePlugin)
    // Register atomic `mention` node before CommonMark's `link` mark so validated
    // `leapmux:` links parse into mention atoms while regular links remain editable marks.
    .use(mentionNode)
    .use(commonmark.filter(p =>
      p !== milkdownInsertHrInputRule
      && p !== milkdownCreateCodeBlockInputRule
      && p !== milkdownStrongInputRule
      && p !== milkdownEmphasisStarInputRule
      && p !== milkdownEmphasisUnderscoreInputRule
      && p !== milkdownInlineCodeInputRule,
    ))
    .use(gfm.filter(p => p !== milkdownStrikethroughInputRule))
    // Behind the presets, whose rules it extends.
    .use(cjkFormatsPlugin)
    // Behind the presets, whose own plugins read the tags first.
    .use(readAsTypedPlugin)
    .use(history)
    .use(markdownPastePlugin)
    .use(clipboard)
    .use(codeHighlightPlugin)
    .use(listener)
    .use(placeholderPlugin)
    .use(listItemEnterPlugin)
    .use(listDeleteFixPlugin)
    .use(tabKeyPlugin)
    .use(codeSpanEscapePlugin)
    .use(codeSpanCaretPlugin)
    .use(typedCodeLanguagePlugin)
    .use(sendPlugin)
    .use(codeBlockEnterPlugin)
    .use(codeBlockBackspacePlugin)
    .use(blockBackspacePlugin)
    .use(formatResetPlugin)
    .use(suppressTextSubstitutionPlugin)
    .use(codeLangPlugin)
    .use(mentionChipPlugin)
    .use(linkClickPlugin)
    .use(linkShortcutPlugin)
    .use(linkBoundaryPlugin)
    .use(linkInputRules)
    .use(hrInputRule)
    .use(listAfterHardBreakRules)
    .use(headingAfterHardBreakRule)
    .use(quoteAfterHardBreakRule)
    .use(orderedListWithParenthesisRule)
    .use(codeBlockInputRule)
    .use(strongInputRules)
    .use(inlineCodeInputRules)
    .use(strikethroughInputRules)

  if (createDocTransactionPlugin)
    editor.use(createDocTransactionPlugin)
  if (opts.leavesEscape)
    editor.use(createLeaveEscapePlugin())

  return editor.create()
}
