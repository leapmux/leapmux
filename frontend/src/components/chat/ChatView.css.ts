import { globalStyle, keyframes, style } from '@vanilla-extract/css'
import { resizeHandleSelectors } from '~/styles/resizeHandle'
import { hideNativeScrollbar } from '~/styles/scrollbar'
import { chipBase } from '~/styles/shared.css'
import { breakpoints, composerContainer, motion } from '~/styles/tokens'
import { CHAT_PAD_LEFT_VAR, CHAT_PAD_RIGHT_VAR, CHAT_RAIL_WIDTH_VAR, COARSE_HIT_PX } from './chatChromeVars'
import { controlBanner } from './ControlRequestBanner.css'
import { contentColumnBleed } from './messageStyles.css'
import { RAIL_TRACK_WIDTH_PX } from './timeline/railDimensions'

export const editorResizeHandle = style({
  height: '4px',
  flexShrink: 0,
  cursor: 'row-resize',
  position: 'relative',
  userSelect: 'none',
  margin: '-2px 0',
  zIndex: 5,
  selectors: resizeHandleSelectors('vertical'),
})

export const editorResizeHandleActive = style({
  selectors: {
    '&::before': {
      background: 'var(--primary) !important',
      height: '1px !important',
    },
  },
})

/**
 * Horizontal inset of the composer box. Deliberately NOT the list's gutter
 * (`CHAT_PAD_LEFT_VAR`, one step wider): the composer is a bordered box on the
 * panel, and the list is a column of rows that run to the panel edge, so the two
 * insets answer different questions and must not be folded into one token.
 */
const COMPOSER_INSET = 'var(--space-3)'

/**
 * The chat list's horizontal gutter, as CSS vars so the band rows can cancel it.
 * An assistant band paints edge to edge: it negates these two values and adds
 * them back as padding (see `bandRow` in ~/components/chat/messageStyles.css.ts),
 * which only works while the gutter has ONE definition. Declared on the chat
 * ROOT rather than on the list: the scroll rail sizes its column from the right
 * gutter and is the list's SIBLING, so a definition on the list itself would be
 * out of its reach. `premeasureRoot` INHERITS them from here, media override
 * included, which is what puts the hidden measurement in the same horizontal
 * geometry as the live list.
 */
const chatGutterVars = {
  [CHAT_PAD_LEFT_VAR]: 'var(--space-4)',
  [CHAT_PAD_RIGHT_VAR]: 'var(--space-4)',
} as const

/**
 * The scroll rail's column, published as a token on the chat root.
 *
 * The rail fills the right-edge strip: its painted 16px track (`railTrack`) stays
 * right-aligned inside the rail box with separate attention, density, and reader lanes,
 * while any wider coarse-pointer hit floor extends leftward as a transparent touch
 * apron. Its box also stops at the gutter on fine pointers, which matters because the
 * rail overlays a row from outside that row's stacking context and stays hit-testable
 * while faded: every pointer event inside the rail's box goes to the rail, and no
 * z-index or pointer-events arrangement inside the row changes that. A box that stops
 * at the gutter cannot receive an event meant for a row's floating action buttons.
 *
 * Two floors keep the column usable where the gutter alone is too thin to press:
 * the phone gutter shrinks to 4px to reclaim text width, and a coarse pointer
 * needs a whole finger. Both floors make the column WIDER than the gutter, so it
 * does overhang the message column -- which is why the row's floating actions are
 * inset by exactly that overhang (see the toolbar rules in
 * ~/components/chat/messageStyles.css.ts). The inset is computed from these same
 * two properties, so it is zero whenever the column is the bare gutter and it
 * tracks either floor automatically.
 */
const chatRailVars = {
  [CHAT_RAIL_WIDTH_VAR]: `max(var(${CHAT_PAD_RIGHT_VAR}), ${RAIL_TRACK_WIDTH_PX}px)`,
} as const

export const container = style({
  'display': 'flex',
  'flexDirection': 'column',
  'height': '100%',
  'overflow': 'hidden',
  // Inline containment lets `EpisodeHeader` align its right inset with `ChatOutline`'s
  // pane-width panel/sheet switch and collapse secondary metadata in narrow split tiles.
  'containerType': 'inline-size',
  'vars': {
    ...chatGutterVars,
    ...chatRailVars,
  },
  '@media': {
    /**
     * Phone gutters. The rail floats over the right edge, so 16px reserved there is pure
     * lost text width; 4px still separates the text from the panel edge. The left drops to
     * 12px rather than matching 4px for two reasons: the span-line stack overhangs the
     * content box by COL_OVERLAP (5px, see ./widgets/SpanLines.css.ts) and `overflowX:
     * hidden` would clip it, and 24px against 4px reads visibly uneven on a 360px viewport.
     *
     * Declared HERE, with the gutter itself, so the rail -- the list's sibling -- narrows
     * with it rather than reading a stale desktop value.
     */
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      vars: {
        [CHAT_PAD_LEFT_VAR]: 'var(--space-3)',
        [CHAT_PAD_RIGHT_VAR]: 'var(--space-1)',
      },
    },
    /**
     * A finger cannot press a 16px strip. The rail's column is the only part of the rail
     * that a track press or a thumb drag can land on, so it takes the finger size directly.
     *
     * Declared as a floor rather than a fixed width, so a wide desktop-class gutter on a
     * touch screen still gives the rail the whole gutter and no more.
     */
    '(pointer: coarse)': {
      vars: {
        [CHAT_RAIL_WIDTH_VAR]: `max(var(${CHAT_PAD_RIGHT_VAR}), ${COARSE_HIT_PX}px)`,
      },
    },
  },
})

export const messageListWrapper = style({
  position: 'relative',
  flex: 1,
  overflow: 'hidden',
  display: 'flex',
  flexDirection: 'column',
})

export const messageListSpacer = style({
  flex: 1,
})

// This wrapper is the direct flex child of the scroll container. It must keep
// the virtual spacer's full height; shrinking it lets the browser clamp
// scrollTop against transient child overflow while virtual rows are swapped.
export const messageListSelectionRoot = style({
  flexShrink: 0,
  overflowAnchor: 'none',
})

/**
 * Flow gap between the virtual spacer and the in-flow tail UI below it.
 *
 * It matches the virtualizer's own gapLargePx. ChatView measures that value
 * from the same token (see the
 * `measureSpaceToken('--space-5', …)` call), so a virtual row and the tail are
 * spaced alike.
 */
const MESSAGE_LIST_ROW_GAP = 'var(--space-5)'

export const messageListContent = style({
  display: 'flex',
  flexDirection: 'column',
  flexShrink: 0,
})

/**
 * Wrapper for in-flow tail siblings below the virtual spacer (compaction,
 * thinking indicator, retry, startup banner). Observing this element lets
 * `ChatView` record every expand, collapse, and line-wrap frame without
 * observing the virtual spacer. Per-child top margins match the row gap for
 * visible siblings while keeping hidden (`display: none`) siblings at zero
 * height and zero gap.
 */
export const tailSiblings = style({
  display: 'flex',
  flexDirection: 'column',
})

globalStyle(`${tailSiblings} > *`, {
  marginTop: MESSAGE_LIST_ROW_GAP,
})

// ChatView reads the top padding and the row gap of this list as the inset of the virtual
// spacer: the distance from scroll coordinate 0 to the top of the spacer (see
// readSpacerInset in ./ChatView.tsx). The sum holds while one row gap separates the flex
// spacer from the block that starts with the virtual spacer. An element added above the
// virtual spacer must join that sum.
export const messageList = style({
  'flex': 1,
  'overflowX': 'hidden',
  'overflowY': 'auto',
  'overflowAnchor': 'none',
  'padding': `var(--space-4) var(${CHAT_PAD_RIGHT_VAR}) var(--space-4) var(${CHAT_PAD_LEFT_VAR})`,
  'display': 'flex',
  'flexDirection': 'column',
  'gap': 'var(--space-3)',
  '@media': {
    /**
     * TOUCH: never a native scrollbar on the chat list, whether or not the rail owns
     * scrolling. The app-wide `::-webkit-scrollbar { width: 8px }` in the global
     * stylesheet (~/styles/global.css.ts) opts every element OUT of Chrome Android's
     * auto-hiding overlay scrollbars, so this list paints a permanent classic 8px bar that
     * eats layout width from an already-narrow text column -- most visibly in the window
     * BEFORE the marks RPC seeds the rail, which is exactly when `messageListRailActive`
     * cannot apply. Scoped to this list; the app-wide rule is left alone.
     *
     * This DELIBERATELY relaxes the "never zero scrollbars" invariant on touch: when the
     * rail is not the owner (the marks RPC failed or lags), a touch viewport now shows
     * NEITHER bar. That is the right trade on a surface where scrolling is direct
     * manipulation and there is no thumb to grab -- see resolveScrollbarOwner, which
     * records the same exception.
     *
     * Keep every `*.css.ts` reference above path-qualified (`~/...` or `./...`). A BARE
     * basename anywhere in a `.css.ts` file, a comment included, makes the vanilla-extract
     * compiler throw "Styles were unable to be assigned to a file" and point at an
     * unrelated line in this file.
     */
    '(pointer: coarse)': {
      scrollbarWidth: 'none',
    },
  },
})

// The WebKit half of the coarse-pointer rule above. `::-webkit-scrollbar` is not
// `&`-anchored, so it cannot be a `selectors` entry and needs its own globalStyle --
// the same shape as messageListRailActive's below.
hideNativeScrollbar(messageList, '(pointer: coarse)')

/**
 * Hides the native scrollbar so ONLY the seq-space ChatScrollRail overlay shows (the
 * browser thumb reflects just the rows of the list, not the whole conversation). Applied to
 * `messageList` only while the rail is actually active (marks seeded); if the marks RPC
 * fails or lags, the native scrollbar stays visible rather than leaving a long
 * conversation with no scrollbar at all. Scoped here -- the app-wide thin scrollbar stays.
 *
 * On COARSE pointers this is redundant: `messageList` hides the native bar there
 * unconditionally (see its `(pointer: coarse)` block), which is a deliberate exception to
 * the fallback described above -- on touch, a viewport with no rail simply has no
 * scrollbar, because scrolling is direct manipulation.
 */
export const messageListRailActive = style({
  scrollbarWidth: 'none',
})
hideNativeScrollbar(messageListRailActive)

/**
 * Shared look of the loading indicators of the chat list ("Loading older messages…",
 * "Loading newer messages…", "Loading messages…"). Each is an absolute
 * OVERLAY pill (a sibling of the scroll container, inside the relative wrapper), NOT in
 * the scroll flow. An in-flow indicator would shift the virtualized content by its
 * height when fetching toggles -- and that shift is invisible to the layout shift
 * (which follows only the virtual rows), so the view bounces by the
 * indicator's height each load cycle and a scrolled reader gets stuck re-triggering the
 * load. As an overlay it never moves the content. pointer-events: none so it can't
 * swallow a scroll/click landing on it. Each variant sets its vertical place.
 */
const loadingIndicatorBase = style({
  position: 'absolute',
  left: '50%',
  transform: 'translateX(-50%)',
  zIndex: 10,
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-4)',
  // Match the scroll-to-bottom button's corner (the base button radius token),
  // not a pill -- both float over the same viewport so they should read as one set.
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--background)',
  border: '1px solid var(--border)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-7)',
  pointerEvents: 'none',
  opacity: 0.95,
})

/**
 * "Loading older messages…" overlay, pinned top-center while the view waits at the top:
 * against the loaded top edge for a fetch, or at the top edge of the list for staged rows.
 */
export const loadingOlderIndicator = style([
  loadingIndicatorBase,
  { top: 'var(--space-3)' },
])

/**
 * "Loading newer messages…" overlay, pinned bottom-center. It takes the scroll-to-bottom
 * button's exact slot (same bottom-center anchor); ChatView hides that button while this is
 * shown so the two never overlap.
 */
export const loadingNewerIndicator = style([
  loadingIndicatorBase,
  { bottom: 'var(--space-3)' },
])

/**
 * "Loading messages…" overlay, centred in the list area. ChatView shows it while loaded
 * rows exist and none is in the list yet, because a row of the first view is not measured.
 */
export const loadingFirstViewIndicator = style([
  loadingIndicatorBase,
  {
    top: '50%',
    transform: 'translate(-50%, -50%)',
  },
])

export const inputArea = style({
  // ONE declaration owns every vertical gap in this column: the pause banner,
  // the input queue and the composer box. The attachment strip is a part of the
  // composer box, where `composerAttachments` in `./AttachmentStrip.css.ts` spaces it.
  //
  // Each of those children keeps its own vertical padding at zero. Padding
  // ADDS where two children meet. It never collapses the way margin does.
  // Each child owned its own spacing before. The queue's bottom padding and
  // the top padding of its neighbour then stacked into 8px, while every other
  // boundary was 4px. The size of one gap also changed with which optional children
  // rendered. A container `gap` does neither.
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  // The composer's own width, named, so the controls inside it can query it.
  //
  // The composer sits inside a resizable tile and a floating window, and either
  // can be a small fraction of the viewport. A VIEWPORT media query therefore
  // answers a question about the wrong box: a 260px composer on a 1200px
  // display rendered "Pause Queue", "Interrupt" and "Send" in full, which
  // crowded the `[+]` button and drove the collapsed text width to zero.
  // `hideInNarrowComposer` in `~/styles/shared.css.ts` queries this name.
  //
  // `inline-size`, not `size`: the query asks about the width alone, and `size`
  // would also apply block containment, which needs a height this column does
  // not have.
  containerType: 'inline-size',
  containerName: composerContainer,
  // Bottom padding is space-1 when the status bar is shown beneath, and
  // space-2 when it's hidden (the status bar's own space-2 bottom padding
  // then provides the gap to the window edge instead).
  padding: `var(--space-1) ${COMPOSER_INSET} var(--space-1)`,
  minHeight: 0,
})

globalStyle(`${inputArea}[data-no-status-bar]`, {
  paddingBottom: 'var(--space-2)',
})

/**
 * The composer's action cluster holds the queue toggle, Interrupt and Send in
 * the corner layout. The full-width layout holds control-request actions and
 * the recovery action when a process needs login recovery.
 *
 * Rendered in the box's top-right (collapsed) or bottom-right (expanded)
 * overlay slot, so it is a plain flex row with a small gap; the positioning
 * lives in the `footerSlot` style in `./markdownEditor/MarkdownEditor.css.ts`.
 *
 * It WRAPS, and it may shrink below its content. This cluster is the only
 * child of `footerSlot`, so `flex-wrap` on the slot itself can never fire --
 * a slot with one item has nothing to move to a second line. Without these two
 * declarations the cluster kept its one-line width, overflowed the slot's
 * capped left edge, and painted over the `[+]` button that the cap exists to
 * protect.
 */
export const actionCluster = style({
  display: 'flex',
  flexWrap: 'wrap',
  justifyContent: 'flex-end',
  alignItems: 'center',
  minWidth: 0,
  gap: 'var(--space-1)',
})

export const controlActionCluster = style([
  actionCluster,
  {
    flex: 1,
  },
])

export const scrollToBottomButton = style({
  position: 'absolute',
  bottom: 'var(--space-3)',
  left: '50%',
  transform: 'translateX(-50%)',
  zIndex: 10,
  width: '36px',
  height: '36px',
  backgroundColor: 'var(--card)',
  boxShadow: 'var(--shadow-medium)',
  opacity: 1,
  transition: 'background-color var(--transition-fast)',
})

/**
 * Inline startup indicator rendered after the last message when the
 * agent is STARTING or STARTUP_FAILED and the user has already queued
 * messages. Keeps the startup panel visible even when the outer Show's
 * fallback-centered empty state is no longer active. Aligned to match
 * the left margin of message rows.
 */
export const startupPanelInline = style({
  marginLeft: '1px',
  color: 'var(--faint-foreground)',
})

export const emptyChat = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  flex: 1,
  color: 'var(--faint-foreground)',
})

export const infoTrigger = style([
  chipBase,
  {
    justifyContent: 'center',
    gap: 'var(--space-1)',
    padding: '2px',
    fontSize: 'var(--text-8)',
    vars: {
      '--context-grid-inactive': 'var(--border)',
      '--context-grid-warning': 'var(--warning)',
    },
    selectors: {
    // Restated because chipBase's own hover rule replaces the declaration
    // block; the grid vars must survive the hover state.
      '&:hover': {
        vars: { '--context-grid-inactive': 'var(--border)', '--context-grid-warning': 'var(--warning)' },
      } as Record<string, unknown>,
    },
  },
])

export const infoRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const infoLabel = style({
  // Match the first line of a wrapped value. Copy buttons stay centered in the row.
  alignSelf: 'flex-start',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-bold)',
  color: 'var(--muted-foreground)',
  whiteSpace: 'nowrap',
  flexShrink: 0,
})

export const infoValue = style({
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-mono)',
  wordBreak: 'break-all',
})

export const infoPathValue = style({
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-mono)',
  flex: '0 1 auto',
  minWidth: 0,
})

export const infoAheadBehind = style({
  flexShrink: 0,
  whiteSpace: 'nowrap',
})

export const infoTabCard = style({
  width: 'max-content',
  maxWidth: 'min(28rem, calc(100vw - var(--space-4) * 2))',
  whiteSpace: 'normal',
})

export const infoTabTitle = style({
  fontSize: 'var(--text-chrome)',
  color: 'var(--foreground)',
  overflowWrap: 'anywhere',
})

export const infoValueText = style({
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  wordBreak: 'break-all',
})

/** A row value that opens something. */
export const infoValueButton = style([infoValueText, {
  padding: 0,
  background: 'none',
  border: 'none',
  textAlign: 'start',
  fontWeight: 'var(--font-normal)',
  cursor: 'pointer',
  selectors: {
    '&:hover': { textDecoration: 'underline' },
    '&:focus-visible': { outline: '2px solid var(--ring)', outlineOffset: '2px' },
  },
}])

/**
 * A row value that leads with an icon. Compose it with `infoValue` or
 * `infoValueText`, which keep the typography.
 *
 * `inline-flex` so the glyph centres against the text; as plain inline content
 * it sits on the text baseline instead. The gap is `--space-1`, half the row's
 * own `--space-2`, so the pair reads as ONE value rather than as another item
 * in the row.
 */
export const infoValueWithIcon = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const infoCopyButton = style([
  chipBase,
  {
    justifyContent: 'center',
    padding: '2px',
    flexShrink: 0,
  },
])

export const infoRows = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  // Every row is behind a `Show`, so an agent with no session id, no branch and
  // no rate-limit row would otherwise render a card narrower than the `[+]` menu
  // it hangs off. The floor belongs to the CONTENT, not to the shared popover
  // class: the to-do and background-task cards size to their own rows.
  minWidth: '240px',
})

export const rateLimitCountdown = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-mono)',
  whiteSpace: 'nowrap',
})

/**
 * A row's RAILED wrapper: the span-line stack beside the content column. Named
 * for the rails, NOT `messageRow`, because `~/components/chat/messageStyles.css.ts`
 * exports a different class under that name -- the bubble row that the band and
 * meta selectors target. Two exports with one name make a reader decide which is
 * meant at every read, and a `:has()` selector written against the wrong one
 * matches nothing at all.
 */
export const railedRow = style({
  display: 'flex',
})

/** The content column beside those rails. */
export const railedRowContent = style({
  flex: 1,
  minWidth: 0,
  // Widen the CLIP box to both panel edges without moving the content box, so a
  // bleeding descendant (a turn-end rule, a user bubble's right side) is not cut
  // off at the content column. `flex: 1` absorbs the negative margins -- the box
  // grows by exactly what they remove, and the equal padding gives the content
  // back its original width -- so a row without a bleeding child is unchanged.
  ...contentColumnBleed,
  // Isolate the bubble's layout/paint so an internal change (e.g. a tool card
  // expanding) doesn't invalidate the span columns beside it. The row itself
  // is also contained (see virtualRow); this inner boundary keeps bubble
  // churn from re-laying-out the sibling SpanLines flex column.
  contain: 'layout paint',
})

// Spacer sized to the whole window height; absolutely-positioned rows live
// inside it so the native scrollbar reflects the full message list.
export const virtualSpacer = style({
  position: 'relative',
  width: '100%',
  flexShrink: 0,
  // We anchor the viewport ourselves (useChatScroll); browser scroll anchoring
  // on the absolutely-positioned children would fight our layout shift.
  overflowAnchor: 'none',
})

// The layer that holds the rows, the gap bridges, and the row skeletons inside the
// spacer. Its transform is the layout shift of the virtualizer (an inline style), so a
// geometry change moves the rows around the content under the reader with no scrollTop
// write. The rows keep their own translateY in content coordinates.
export const virtualLayer = style({
  position: 'absolute',
  top: 0,
  left: 0,
  right: 0,
})

// A single virtualized message row, positioned by translateY. Rows own no
// out-of-box decorations — the span-line segments that cross the inter-row
// gap render in the SpanLineGapBridges overlay, a SIBLING of the rows — so
// each row can contain its layout and paint: a tool card expanding, a
// highlight landing, or any other in-row change invalidates that row alone
// instead of leaking into sibling layout. (`contain: size` must stay OFF:
// rows size to content, which is what the height measurement reads. And no
// `content-visibility`: skipping offscreen rendering would collapse the very
// heights the premeasure pipeline exists to capture.)
export const virtualRow = style({
  'position': 'absolute',
  'top': 0,
  'left': 0,
  'right': 0,
  'contain': 'layout paint',
  'transition': 'opacity var(--transition)',
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      transition: 'none',
    },
  },
})

const skeletonFadeOut = keyframes({
  from: { opacity: 1 },
  to: { opacity: 0 },
})

// A skeleton on its way out: mounted fresh for the crossfade beat, so it must
// ANIMATE to transparent (a transition would need a prior styled state).
// `motion.medium` on both sides — this duration and ChatView's
// SKELETON_CROSSFADE_MS linger timer — so the fade and the unmount can't
// drift apart; `forwards` holds opacity 0 for any scheduling slack.
export const rowSkeletonClosing = style({
  'animation': `${skeletonFadeOut} ${motion.medium}ms ease forwards`,
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      animation: 'none',
      opacity: 0,
    },
  },
})

// The in-row crossfade copy: when a fling skeleton upgrades to the real
// bubble, a fading-out skeleton copy sits absolutely on top of the fresh
// content for one transition beat. It covers the row from its top to its
// bottom, and the skeleton fills it (see ChatRowSkeleton in
// ./widgets/ChatRowSkeleton.tsx). Inert — it must never intercept clicks on
// the content beneath.
export const rowSkeletonUpgradeOverlay = style({
  position: 'absolute',
  top: 0,
  left: 0,
  right: 0,
  bottom: 0,
  pointerEvents: 'none',
})

export const premeasureRoot = style({
  position: 'fixed',
  top: 0,
  left: 0,
  visibility: 'hidden',
  pointerEvents: 'none',
  overflow: 'hidden',
  zIndex: -1,
  contain: 'layout paint',
  // Deliberately no `vars: chatGutterVars` here. This element is a descendant of
  // `container`, so it already INHERITS the gutter -- media override and all. A
  // restatement would carry the desktop values only, and below breakpoints.sm the
  // measured row would then read a 16px gutter where the live row reads 4px. That
  // costs nothing on a band, whose margins and padding cancel, but a bleeding
  // DESCENDANT (a turn-end rule) resolves its negative margins straight from these
  // two values: it would measure a whole gutter wider than it renders, wrap its
  // label at the wrong width, and commit a short height into the offset map.
})

// Sized to the premeasure root's own width, which ChatView sets to the live
// list's CONTENT width. Deliberately no `width: 100%`: with border-box sizing a
// band row's negative gutter margins plus its equal padding would leave a
// content box two gutters too narrow, so band text would wrap differently here
// than in the list and commit a wrong height. A block box with auto width
// resolves to the containing block minus its own margins, which lands on the
// live row's content width for a band and a non-band alike.
export const premeasureRow = style({
  display: 'flow-root',
  position: 'relative',
})

export const editorPanelWrapper = style({
  flexShrink: 0,
  backgroundColor: 'var(--background)',
  // A request and its reply can together exceed the visible pane when the
  // keyboard opens. Give the composer the space left after the status bar.
  selectors: {
    [`&:not([hidden]):has(${controlBanner})`]: {
      display: 'flex',
      flexDirection: 'column',
      flexShrink: 1,
      minHeight: 0,
    },
  },
})

export const infoAttemptLink = style({
  display: 'inline',
  padding: 0,
  height: 'auto',
  minHeight: 0,
  fontSize: 'inherit',
  lineHeight: 'inherit',
  fontWeight: 'inherit',
  verticalAlign: 'baseline',
  color: 'var(--primary)',
  background: 'transparent',
  border: 'none',
  textDecoration: 'underline',
  selectors: {
    '&:hover': { background: 'transparent' },
    '&:focus-visible': { outline: '2px solid var(--ring)', outlineOffset: '2px' },
  },
})
