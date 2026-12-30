// Focused render capabilities, named for the component that reads them.
// MessageBubble assembles these capabilities. Each child receives only the
// intersection that it uses. A result body cannot reach the resolver or a store.
//
// MessageBubble supplies reactive members as getters or functions. Spreading that
// assembly would freeze one pass, so a streaming row would draw stale output.

import type { FileImageSource } from './fileImageResolver'
import type { MessageRenderCache } from './messageRenderCache'
import type { MessageUiKey } from './messageUiKeys'
import type { ToolCall } from './model/toolCall'
import type { RenderReadiness } from './renderReadiness'
import type { ArtifactInlineContext } from '~/components/artifacts/artifactInlineContext'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import type { MarkdownMermaidSegment } from '~/lib/markdownSegments'
import type { BackgroundTaskItem } from '~/stores/chatBackgroundTasks'
import type { ToolProgressEntry } from '~/stores/chatToolProgress'

/**
 * What the markdown and ANSI body renderers need from their surroundings: the
 * caches, the two pause flags that keep a hidden or scroll-critical pass from
 * dispatching syntax work, and where a body reports that its content is pending.
 */
export interface MarkdownRenderContext {
  artifact?: ArtifactInlineContext | undefined
  /** A standalone slide deck in the focused tile can take bracket keys from the tab strip. */
  carouselTabActive?: boolean | undefined
  sourceViewInParent?: boolean
  /** Open a diagram from this document or its published version. */
  openMermaidInTab?: ((diagram: MarkdownMermaidSegment) => void) | undefined
  artifactBlocks?: boolean | undefined
  /** Opt-in: emit `data-md-line-start`/`data-md-line-end` and `anchors` line map for file previews. */
  sourceLines?: boolean | undefined
  /**
   * Per-row/content-version render-derivation cache shared by visible + premeasure
   * mounts. Carries `| undefined` because a mounted row context can resolve its
   * `renderCache` getter to undefined while the host is absent. That row is a valid
   * markdown context, and undefined is the live "absent for now" state.
   */
  renderCache?: MessageRenderCache | undefined
  /**
   * Hidden premeasurement pass: keep structure, skip timers and syntax work. A
   * Markdown body is the exception: it renders in the worker in this pass too,
   * because the row measures and reveals only once its Markdown is final.
   */
  premeasureMode?: boolean
  /**
   * Where an asynchronous body reports that its content is pending, so its row
   * copy stays hidden and commits no height until the body is ready. These bodies
   * report here:
   * - A Markdown body while the Markdown worker renders it.
   * - An edit diff over two texts (through ToolResultRenderContext) while the
   *   diff worker computes its hunks. A pre-parsed patch answers synchronously
   *   from its own hunks without invoking the diff worker.
   * - A diff view (DiffView) until Pierre completes its initial paint into
   *   Shadow DOM (in-place diff replacements report `replacing` instead so
   *   the previous diff stays visible until the replacement commits).
   * - A file image (ImageResultView) while it does not know the height of its
   *   picture: while its size read runs, and while it reads an image whose size no
   *   source gives.
   *
   * Absent outside a chat row: a body that waits for a worker then shows its own
   * skeleton. The file viewer passes a scope of its own to its diff view.
   */
  readiness?: RenderReadiness | undefined
  /**
   * The visible pass is scroll-critical: defer worker syntax jobs until it
   * clears. A Markdown body that shows nothing yet still dispatches its render,
   * because its row stays hidden until the render lands.
   */
  syntaxHighlightingPaused?: () => boolean
  /** A browser text selection is active: do not replace selected text nodes. */
  textSelectionActive?: () => boolean
  /**
   * The row sits outside the near-viewport band: its upgrades are low-priority.
   * Carries `| undefined` because a mounted row context can resolve its
   * `rowOffscreen` getter to undefined while the host is absent. That row is a valid
   * markdown context, and undefined is the live "absent for now" state.
   */
  rowOffscreen?: (() => boolean) | undefined
  /** ISO timestamp of the owning message (used to anchor relative dates in Gantt diagrams). */
  createdAt?: string | undefined
  /** Read a persisted per-block string UI state value (readable in premeasureMode as well). */
  getBlockUiState?: ((blockKey: string) => string | undefined) | undefined
  /** Write a persisted per-block string UI state value (undefined in premeasureMode). */
  setBlockUiState?: ((blockKey: string, value: string) => void) | undefined
  /** Prefix prepended to per-block UI state keys across sibling Markdown bodies in one row. */
  blockKeyPrefix?: string | undefined
  /**
   * Logical scope for local Markdown image caching (such as a chat message ID,
   * artifact revision ID, or Markdown viewer snapshot). Different scopes validate
   * file freshness so overwritten image files load their new bytes while earlier
   * scopes keep their cached snapshot in the current session.
   */
  imageScope?: string | undefined
  /** Invoked when a fragment link has no matching `data-md-anchor` inside the rendered document (already decoded without leading `#`). */
  onUnresolvedFragment?: ((fragment: string) => void) | undefined
  /** Invoked before scrolling when a fragment link jumps to a matching `data-md-anchor` inside the rendered document. */
  onAnchorJump?: ((anchor: string) => void) | undefined
  /** Invoked after rendered Markdown content (flat HTML or rich segments) is applied to the DOM. */
  onContentApplied?: (() => void) | undefined
  /** Top clearance in pixels kept above an anchor target when scrolling inside a container with a floating toolbar. */
  anchorScrollClearancePx?: number | undefined
  /** Keep the previously rendered Markdown document visible while the worker renders replacement text (for in-place artifact revision switches). */
  keepPreviousWhileRendering?: boolean | undefined
}

/** Document-scoped MarkdownRenderContext hooks that must not leak into isolated carousel slides. */
export const ISOLATED_DOCUMENT_CONTEXT_OVERRIDES: Partial<MarkdownRenderContext> = {
  onContentApplied: undefined,
  onAnchorJump: undefined,
  onUnresolvedFragment: undefined,
  anchorScrollClearancePx: undefined,
  keepPreviousWhileRendering: undefined,
}

/**
 * Overlay own properties from `overrides` onto a descriptor-forwarding copy of
 * `base`. Walks `base`'s prototype chain up to `Object.prototype` so reactive
 * getters on both plain contexts and `Object.create(baseContext)` overlays stay
 * live without premature evaluation, binds every forwarded read/write to `base`,
 * preserves `Symbol` keys and non-enumerable own/overlay properties (such as
 * `createRowBodyContext`'s `getMessageUiState`/`setMessageUiState`), and skips
 * non-enumerable class prototype members such as `constructor`.
 */
export function overlayRenderContext<T extends object>(
  base: T | undefined,
  overrides: Partial<T>,
): T {
  const overlay = {} as T
  const overrideKeys = new Set<PropertyKey>(Reflect.ownKeys(overrides))

  if (base !== undefined) {
    const seen = new Set<PropertyKey>(overrideKeys)
    for (
      let proto: object | null = base;
      proto !== null && proto !== Object.prototype;
      proto = Object.getPrototypeOf(proto) as object | null
    ) {
      for (const key of Reflect.ownKeys(proto)) {
        if (seen.has(key))
          continue
        const descriptor = Object.getOwnPropertyDescriptor(proto, key)
        if (!descriptor)
          continue
        const isAccessor = descriptor.get !== undefined || descriptor.set !== undefined
        const isInheritedClassMember = proto !== base
          && !descriptor.enumerable
          && !isAccessor
          && Object.hasOwn(proto, 'constructor')
        if (isInheritedClassMember)
          continue
        seen.add(key)
        const canWrite = isAccessor
          ? descriptor.set !== undefined
          : descriptor.writable === true
        Object.defineProperty(overlay, key, {
          get: () => Reflect.get(base, key, base),
          ...(canWrite
            ? {
                set: (value: unknown) => {
                  Reflect.set(base, key, value, base)
                },
              }
            : {}),
          enumerable: descriptor.enumerable || isAccessor,
          configurable: true,
        })
      }
    }
  }

  for (const key of overrideKeys) {
    const descriptor = Object.getOwnPropertyDescriptor(overrides, key)
    if (descriptor)
      Object.defineProperty(overlay, key, descriptor)
  }

  return overlay
}

/**
 * Return a descriptor-forwarding copy of `context` whose `readiness` property is
 * set to `readiness` without evaluating any reactive getter on `context`.
 */
export function withRenderReadiness(
  context: MarkdownRenderContext | undefined,
  readiness: RenderReadiness | undefined,
): MarkdownRenderContext | undefined {
  if (context === undefined && readiness === undefined)
    return undefined
  return overlayRenderContext<MarkdownRenderContext>(context, { readiness })
}

/**
 * Return a descriptor-forwarding copy of `context` whose `blockKeyPrefix`
 * composes `scope` onto any outer prefix without evaluating getters on `context`.
 */
export function withBlockKeyScope<T extends MarkdownRenderContext>(
  context: T,
  scope: string,
): T
export function withBlockKeyScope<T extends MarkdownRenderContext>(
  context: T | undefined,
  scope: string,
): T | undefined
export function withBlockKeyScope<T extends MarkdownRenderContext>(
  context: T | undefined,
  scope: string,
): T | undefined {
  if (context === undefined || scope === '')
    return context
  return overlayRenderContext<T>(context, {
    get blockKeyPrefix() {
      return `${context.blockKeyPrefix ?? ''}${scope}`
    },
  } as Partial<T>)
}

/** Return true when a renderer must keep the displayed syntax stable. */
export function shouldPauseSyntaxHighlighting(context: MarkdownRenderContext | undefined): boolean {
  return context?.premeasureMode === true || isDisplayHeld(context)
}

/**
 * Return true while the DOM that a body shows must not change: the view scrolls,
 * and a change would move the scroll anchor, or the reader selects text in it.
 */
export function isDisplayHeld(context: MarkdownRenderContext | undefined): boolean {
  return context?.syntaxHighlightingPaused?.() === true || context?.textSelectionActive?.() === true
}

/** The per-row UI toggles a remount-sensitive renderer keeps through its host. */
export interface MessageUiState {
  get: (key: MessageUiKey) => boolean | undefined
  set: (key: MessageUiKey, value: boolean) => void
}

/** The stored expansion state that a mounted row can read and change. */
export interface MessageUiRenderContext {
  expandAgentThoughts?: boolean
  getMessageUiState?: ((key: MessageUiKey) => boolean | undefined) | undefined
  setMessageUiState?: ((key: MessageUiKey, value: boolean) => void) | undefined
}

/** The directories that a result uses to shorten a displayed path. */
export interface PathRenderContext {
  workingDir?: string | undefined
  homeDir?: string | undefined
}

/**
 * Loading and opening the images one row drew.
 *
 * Assembled where the message and the agent are both in scope, so a renderer only
 * states WHICH image. `deferLoad` holds the read of an image whose size is known: a
 * hidden premeasure pass and a row far from the view both draw the box of the image,
 * and wait until the row is real. The read of the image SIZE is never deferred: the
 * row reserves the image box from it, so the hidden copy measures the height that
 * the row keeps. An image whose size no source gives is never deferred either: only
 * the image gives the height of its row, so every copy of the row reads it at once.
 */
export interface ImageRenderActions {
  /** The file-backed images of the row: their reads, and what the host holds of them. */
  files: FileImageSource
  /**
   * Open the image in its own tab. ChatView offers this action inside the expanded viewer.
   */
  openImage?: (image: { index: number, filePath?: string, title?: string }) => void
  /**
   * True while the read of an image whose size is known must wait: in a hidden
   * premeasure pass, and in a row far from the view.
   */
  deferLoad: () => boolean
  /** True while the pass is a hidden measurement, which decodes inline data eagerly. */
  premeasurePass: () => boolean
}

/**
 * The diff preference a diff body draws by, as a getter: the toolbar may flip it
 * mid-row and the body re-reads rather than holding the value of one pass.
 */
export interface DiffRenderActions {
  view: () => DiffViewPreference
}

/**
 * Resolving a subagent row and opening its transcript, without the store.
 *
 * The background-task REGISTRY is a live store with far more than a recipient chip
 * reads; this states the two operations a row's own rendering needs.
 */
export interface SubagentNavigation {
  /** The registry row a spawn key addresses, or undefined when none is held. */
  row: (registryKey: string) => BackgroundTaskItem | undefined
  /**
   * Open (or activate, or revive) a subagent's tab from its registry row.
   *
   * OPTIONAL, and the recipient chip reads the absence: a host that supplies no
   * opener has nowhere to send a click, so the label stays plain text rather
   * than posing as a control.
   */
  open?: (item: BackgroundTaskItem) => void
}

/**
 * The reader's decisions about the automatic reviews that one row drew.
 *
 * Assembled where the message and the agent are both in scope, so a renderer only
 * states WHICH review. Absent when the host cannot record a decision: an agent that
 * is not running, a subagent's transcript, an isolated preview.
 */
export interface ReviewActions {
  /**
   * Record the reader's approval of one denied review, so the agent may retry the
   * action once. Resolves when the worker recorded the approval.
   */
  approveDenied: (reviewId: string) => Promise<void>
}

/** The live output of a call that has not returned, read by the row drawing its tail. */
export interface ToolProgressSource {
  liveTail: () => ToolProgressEntry | undefined
}

/** The capabilities that the common tool-row layout uses. */
export interface ToolLayoutContext extends MarkdownRenderContext {
  onCopyJson?: () => void
  jsonCopied?: () => boolean
  spanColor?: number
  toolProgress?: ToolProgressSource
}

/** The complete, focused capability set that result components can receive. */
export interface ToolResultRenderContext extends ToolLayoutContext, MessageUiRenderContext, PathRenderContext {
  completionHeader?: boolean
  diffView?: () => DiffViewPreference
  onReply?: ((quotedText: string) => void) | undefined
  hasOuterToolbar?: boolean
  /**
   * True when the row's message belongs to no tool span. Then no other row of its call
   * exists: no pending row follows it, and no result row replaces it. So the row draws
   * the preview of its call itself (see ToolKindRenderer.pending).
   */
  loneCall?: boolean
  /** The companion preview has output that this row's Expand control can reveal. */
  pendingPreviewExpandable?: boolean
  hasPendingPreview?: boolean
  /** Keep the painted tool row collapsed while its expanded header is being resolved. */
  headerExpansionPending?: boolean
  /**
   * Reports whether the row offers Expand: its meta states a collapsible body, or its
   * header clips words that only Expand shows (its title or its summary line). A row
   * whose actions the outer toolbar draws (`hasOuterToolbar`) offers Expand there exactly
   * when it does here.
   */
  onExpandableChange?: (expandable: boolean) => void
  subagents?: SubagentNavigation
  images?: ImageRenderActions
}

/** Markdown and stored expansion state for a prose row with one expand control. */
export interface ExpandableMarkdownRenderContext extends MarkdownRenderContext, MessageUiRenderContext {
  expandUiKey?: MessageUiKey
}

/** Tool-layout and stored expansion capabilities for an agent prompt. */
export interface ExpandableToolLayoutContext extends ToolLayoutContext, MessageUiRenderContext {
  expandUiKey?: MessageUiKey
}

/** The plan body, its common tool layout, and its reply action. */
export interface PlanRenderContext extends ToolLayoutContext {
  onReply?: ((quotedText: string) => void) | undefined
}

/** Markdown, and the tab titles that a message from another agent states its sender by. */
export interface UserMessageRenderContext extends MarkdownRenderContext {
  /**
   * The title of the tab with this id, or undefined when the browser holds no such
   * tab or the tab has no title. Absent outside a host that holds tabs. Carries
   * `| undefined` because a mounted row context resolves its getter to undefined
   * while the host is absent.
   */
  tabTitle?: ((tabId: string) => string | undefined) | undefined
  /** Focus an open Browser tab referred to by a `leapmux-browser-pick` card. */
  onFocusBrowserTab?: ((tabId: string) => void) | undefined
  /** Promote a picked element's crop image from its owning Browser tab into Artifacts. */
  onSavePickCrop?: ((tabId: string, pickId: string) => Promise<void>) | undefined
}

/** The capability union that the exhaustive row renderer dispatches. */
export interface RowRenderContext extends ToolResultRenderContext, UserMessageRenderContext {
  expandUiKey?: MessageUiKey
  reviews?: ReviewActions | undefined
  /**
   * The newest call of the row's tool span that the browser holds, which a REQUEST row
   * heads itself with (see ToolMessage). Undefined for every other row, and while the
   * browser holds no newer side of the span.
   */
  toolHeader?: ToolCall | undefined
}

/**
 * Assemble {@link ReviewActions} from the host's approval handler and the row's
 * message id. THE one assembly, for the reason {@link subagentsFrom} gives.
 *
 * Both members are read at call time, so the one object stays valid while the host
 * gains or loses its handler. The host decides when to offer the object at all; a
 * call after the handler left fails instead of doing nothing, so the button that
 * made it shows the failure.
 */
export function reviewActionsFrom(host: {
  messageId: () => string
  approveAutoReviewDenial: () => ((messageId: string, reviewId: string) => Promise<void>) | undefined
}): ReviewActions {
  return {
    approveDenied: async (reviewId) => {
      const approve = host.approveAutoReviewDenial()
      if (approve === undefined)
        throw new Error('This agent cannot record the approval now.')
      await approve(host.messageId(), reviewId)
    },
  }
}

/**
 * Assemble {@link SubagentNavigation} from the orchestration members its scope
 * holds. THE one assembly: MessageBubble builds its context's capability here, and
 * an isolated mount (a test, a preview) builds the same thing from the same parts,
 * so the two cannot disagree about what the capability reads.
 */
export function subagentsFrom(host: {
  backgroundTask?: (registryKey: string) => BackgroundTaskItem | undefined
  openSubagent?: (item: BackgroundTaskItem) => void
} | undefined): SubagentNavigation | undefined {
  const row = host?.backgroundTask
  const open = host?.openSubagent
  return row !== undefined || open !== undefined
    ? {
        row: row ?? (() => undefined),
        ...(open === undefined
          ? {}
          : { open }),
      }
    : undefined
}

/**
 * Assemble {@link ImageRenderActions} from the image files of the row, the open
 * handler and the two load gates. THE one assembly, for the reason
 * {@link subagentsFrom} gives.
 *
 * Every member that a row always has is required, so a host cannot leave out a part
 * and lose the box of its images with no error. A test takes the members that it does
 * not set from `testImageActions` (`~/test-support/imageActions`).
 */
export function imageActionsFrom(host: {
  files: FileImageSource
  openImage?: (image: { index: number, filePath?: string, title?: string }) => void
  /** See ImageRenderActions.deferLoad. */
  deferLoad: () => boolean
  /** See ImageRenderActions.premeasurePass. */
  premeasurePass: () => boolean
}): ImageRenderActions {
  return {
    files: host.files,
    ...(host.openImage !== undefined
      ? { openImage: host.openImage }
      : {}),
    deferLoad: host.deferLoad,
    premeasurePass: host.premeasurePass,
  }
}
