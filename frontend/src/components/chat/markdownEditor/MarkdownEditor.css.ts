import { globalStyle, keyframes, style } from '@vanilla-extract/css'
import { compactControlHeight } from '~/components/common/CompactControl.css'
import { codeBlockCode, codeBlockPre } from '~/styles/codeBlock'
import { popoverBase } from '~/styles/popover.css'
import { controlBanner, paginationContainer } from '../ControlRequestBanner.css'
import { codeSurface } from '../syntaxTokenColors.css'

export const container = style({
  position: 'relative',
  display: 'flex',
  flexDirection: 'column',
  width: '100%',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--background)',
  overflow: 'hidden',
  // The composer button height comes from the same compact-control source as
  // each action button and small pill. The `[+]` button, the editor wrapper,
  // the separator, and the ProseMirror padding use this value.
  vars: {
    '--editor-btn-h': compactControlHeight,
    // Collapsed-mode left padding of the text area: the `[+]` button's left
    // offset + its width + a gap. Declared here so the stylesheet below and
    // the expand/collapse measurement in MarkdownEditor.tsx read one value
    // instead of each spelling the same calc().
    '--editor-left-pad': 'calc(var(--space-1) + var(--editor-btn-h) + var(--space-1))',
  },
  selectors: {
    '&:focus-within': {
      borderColor: 'var(--ring)',
    },
    // As a text field: the color of the fault stays while the field has the focus.
    '&:has(.ProseMirror[aria-invalid="true"])': {
      borderColor: 'var(--danger)',
    },
  },
})

/**
 * A box with no `[+]` button reserves no column for one.
 *
 * The VARIABLE is overridden, not the padding, so every value derived from it
 * moves together: the ProseMirror's left padding, the action slot's width cap,
 * the full-width footer's left edge, and the hidden probe in `./editorLayout`
 * that measures the collapsed left pad through inheritance. A rule that
 * overrode the padding alone would leave those three measuring a column that no
 * longer exists.
 */
globalStyle(`${container}:not([data-plus])`, {
  vars: {
    '--editor-left-pad': 'var(--editor-field-pad, var(--space-2))',
  },
})

/**
 * The editor row holds the editor body and the two overlay slots: the `[+]`
 * button (left) and the action cluster (right). The slots are absolutely
 * positioned so they can hug the top corners when the content is a single
 * line, and the bottom corners once it expands — driven by the container's
 * `data-expanded` attribute. The editor's horizontal padding reserves room so
 * typed text never underlaps the overlays.
 */
export const editorRow = style({
  'position': 'relative',
  'display': 'flex',
  'flex': 1,
  // Center the editor wrapper vertically so the text/placeholder sits between
  // the top edge and the bottom-anchored buttons, with equal gaps above and below.
  // Min-height fits the compact button height plus a space-1 gap above and below.
  'alignItems': 'center',
  'minHeight': 'calc(var(--editor-btn-h) + var(--space-1) * 2)',
  // The expanded state reserves the button row here (see below). Animating it
  // is what grows and shrinks the box as the layout mode flips.
  '@media': {
    '(prefers-reduced-motion: no-preference)': {
      transition: 'padding-bottom var(--transition)',
    },
  },
})

export const plusSlot = style({
  position: 'absolute',
  // Anchored at the bottom in BOTH states. The box grows/shrinks via the
  // editor row's animated padding-bottom, and the buttons ride the bottom
  // edge smoothly — no jump on expand or collapse. In collapsed mode the box
  // is short, so the buttons sit near the top (overlaid at the edges); in
  // expanded mode the box is taller and the buttons are in the bottom row.
  bottom: 'var(--space-1)',
  left: 'var(--space-1)',
  zIndex: 1,
  display: 'flex',
  alignItems: 'center',
  pointerEvents: 'none',
})

export const footerSlot = style({
  position: 'absolute',
  bottom: 'var(--space-1)',
  right: 'var(--space-1)',
  // Never reach into the `[+]` button's column.
  //
  // This slot and `plusSlot` are both absolute on the same bottom line, one
  // anchored right and one anchored left, inside the same containing block.
  // With an auto width and no cap, a wide action row grows leftward across the
  // `[+]`. It wins the paint, because it comes later in the DOM at an equal
  // `z-index`. Its children re-enable pointer events, so it also takes the
  // clicks. A narrow composer with Pause, Interrupt and Send in the row is
  // where this happens.
  //
  // The cap stops the box one `space-1` to the right of the `[+]`. The CONTENT
  // has to be able to give way as well: `actionCluster` in
  // `~/components/chat/ChatView.css.ts` is this slot's only child, so the
  // `flex-wrap` that moves a button onto a second line belongs there, and the
  // cluster also declares `min-width: 0` so the cap can actually compress it.
  // `editorLayout` measures the slot's height into `--editor-actions-h`,
  // and the expanded layout reserves it, so a wrapped row pushes the text up
  // instead of covering it.
  //
  // `:not([data-full-width])`, because the control-request row fixes BOTH its
  // edges with `left` and `right` below. A cap there over-constrains the box,
  // and the browser then drops `right` and the row stops reaching the corner.
  // Scoping the cap is what lets the two layouts stay exclusive, instead of one
  // declaring a cap that the other has to undo.
  zIndex: 1,
  display: 'flex',
  justifyContent: 'flex-end',
  alignItems: 'center',
  gap: 'var(--space-1)',
  pointerEvents: 'none',
  selectors: {
    '&:not([data-full-width])': {
      maxWidth: 'calc(100% - var(--editor-left-pad) - var(--space-1))',
    },
  },
})

// Children of the overlay slots re-enable pointer events (the slot itself is
// pass-through so the empty corners don't block the editor beneath).
globalStyle(`${plusSlot} > *`, {
  pointerEvents: 'auto',
})
globalStyle(`${footerSlot} > *`, {
  pointerEvents: 'auto',
})

// The chrome the footer slot's ACTION buttons share (Pause, Interrupt, Send and
// the control-request actions).
//
// SIZE is not here. Each action reads the shared compact-control style, and
// `--editor-btn-h` comes from the same source. A size here would reach the real
// pill radios but not their overlay copies, which would split their geometry.
//
// Two things in the slot are NOT action buttons, and each is excluded.
//
// The pagination zone. Its items are square 22px page numbers that state their
// own chrome, and this rule outranks them: `.footerSlot button` is (0,1,1)
// against `paginationItem`'s (0,1,0). The exclusion specifies the CENTER zone
// rather than the item, so a future non-action control placed there keeps its
// own chrome too.
//
// A RADIO. It is one segment of a composite control -- `PillGroup`, which the
// permission and allow-scope groups draw -- and that control owns its own
// metrics. The exclusion is by role rather than by zone because a pill group
// sits in the same zone as the actions it qualifies, so no zone separates them.
//
// A pill group is also the case where overriding a segment does more than
// resize it. `PillGroup` paints the selected label TWICE: the real radio, and a
// `<span>` copy in the sliding overlay that must cover that radio exactly. This
// rule reaches the radios and not the copies, so the padding and font size it
// forced laid the two rows out to different widths -- the copies' dividers fell
// off the option boundaries, and the moving fill appeared to spill into the
// next option.
globalStyle(`${footerSlot} button:not(.${paginationContainer} button):not([role="radio"])`, {
  gap: 'var(--space-1)',
  borderRadius: 'var(--radius-small)',
})

// Expanded state: buttons stay anchored at bottom:var(--space-1) — the animated
// padding-bottom growth on the editor row moves them down naturally. Only z-index and
// pointer-events change (the buttons become interactive in expanded mode).
globalStyle(`${container}[data-expanded] ${plusSlot}`, {
  zIndex: 0,
  pointerEvents: 'auto',
})

globalStyle(`${container}[data-expanded] ${footerSlot}`, {
  zIndex: 0,
  pointerEvents: 'auto',
})

// Control-request footers (full-width two-zone action rows) stretch across the
// box instead of hugging the right corner.
//
// The left edge stops at `--editor-left-pad`, not at `space-1`, because the
// `[+]` button sits at `space-1` on this same bottom line and stays rendered
// during a control request. A row that started at `space-1` covered it
// outright, which a narrow composer made obvious. This rule sets no
// `max-width`: the base rule above scopes its cap to
// `:not([data-full-width])`, so there is nothing here to undo.
globalStyle(`${container}[data-expanded] ${footerSlot}[data-full-width]`, {
  left: 'var(--editor-left-pad)',
  right: 'var(--space-1)',
  alignItems: 'flex-end',
})

/**
 * The link edit popover: a URL field, Save, and remove, on one row.
 *
 * Sized so the row can never overflow. Everything here shrinks — the box caps
 * at a readable width and at the viewport, the form may shrink below its
 * content, and the field gives up width before the buttons do. The field used
 * to carry a fixed `220px` and the form could not shrink, so the row was wider
 * than the box that held it: with `overflow-y` inherited from the popover
 * chrome, CSS computes `overflow-x` to `auto` as well, and the card grew a
 * horizontal scrollbar with the remove button pushed out of view.
 */
export const linkPopover = style([
  popoverBase,
  {
    boxSizing: 'border-box',
    width: 'fit-content',
    maxWidth: 'min(28rem, calc(100vw - var(--space-4) * 2))',
    backgroundColor: 'var(--card)',
    border: '1px solid var(--border)',
    borderRadius: 'var(--radius-medium)',
    padding: 'var(--space-1)',
    boxShadow: 'var(--shadow-large)',
  },
])

export const linkPopoverForm = style({
  display: 'flex',
  gap: 'var(--space-1)',
  alignItems: 'center',
  // A flex item of the popover. Both are needed for it to shrink with the box
  // rather than push past it: `minWidth: 0` lifts the automatic min-content
  // floor, and the full width keeps it filling the card when there is room.
  minWidth: 0,
  width: '100%',
})

export const linkPopoverInput = style({
  'all': 'unset',
  'boxSizing': 'border-box',
  'fontSize': 'var(--text-7)',
  'padding': 'var(--space-1) var(--space-2)',
  'border': '1px solid var(--border)',
  'borderRadius': 'var(--radius-small)',
  'backgroundColor': 'var(--background)',
  'color': 'var(--foreground)',
  // The field absorbs the row's slack and yields first when the box is narrow,
  // so the two buttons stay reachable at any width. `all: unset` resets
  // `min-width` to `auto`, which would otherwise give an input its default
  // size and reintroduce the overflow.
  'flex': '1 1 14rem',
  'minWidth': 0,
  ':focus-visible': {
    borderColor: 'var(--ring)',
  },
  '::placeholder': {
    color: 'var(--faint-foreground)',
  },
})

export const codeLangPopoverContent = style({
  width: '280px',
})

export const editorWrapper = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minWidth: 0,
  // Min-height matches one line of text (font-size * line-height) plus the
  // ProseMirror's top/bottom padding (space-1 * 2), so the editor wrapper is
  // exactly as tall as its content — no extra space to misalign the placeholder.
  minHeight: 'var(--editor-btn-h)',
  maxHeight: '50vh',
  overflowY: 'auto',
})

// A drag resizes the text area, excluding the border and the action row.
// Match the line and padding of the editable even when the font size changes.
const composerLine = 'max(var(--editor-btn-h), calc(1lh + var(--space-1) * 2))'
globalStyle(`${editorWrapper}[data-chat-input]`, { minHeight: composerLine })

/**
 * Separator between the text area and the button row in expanded mode.
 * Absolutely positioned at the top of the button reservation (the editor row's
 * padding-bottom area). Transparent by default; fades to var(--border) in
 * expanded mode.
 */
export const editorSeparator = style({
  'position': 'absolute',
  'left': 0,
  'right': 0,
  // Sit one space-1 above the action row's top, so there's a gap between the
  // separator and the row. Row top = bottom(space-1) + the row's measured
  // height; the separator is space-1 above that. The fallback is one button
  // height, which is what the row measures until the ResizeObserver runs.
  'bottom': 'calc(var(--editor-actions-h, var(--editor-btn-h)) + var(--space-1) * 2)',
  'height': '1px',
  'backgroundColor': 'transparent',
  'pointerEvents': 'none',
  'zIndex': 0,
  '@media': {
    '(prefers-reduced-motion: no-preference)': {
      transition: 'background-color var(--transition)',
    },
  },
})

// Expanded state: the separator becomes visible only when a bottom row exists.
globalStyle(`${container}[data-expanded][data-footer] ${editorSeparator}`, {
  backgroundColor: 'var(--border)',
})

// Stretch Milkdown's root wrapper and ProseMirror surface across the full
// height of `editorWrapper` (for example in the draft launcher or goal dialog
// where `minHeight` makes the wrapper taller than one line), so clicking
// anywhere inside `editorWrapper` hits the editable `.ProseMirror` box and
// focuses it. `flex: 1 0 auto` grows to fill shorter wrappers without shrinking
// below content height when `editorWrapper` scrolls.
globalStyle(`${editorWrapper} > .milkdown`, {
  // The origin of the caret that createCodeSpanCaretPlugin draws.
  position: 'relative',
  display: 'flex',
  flexDirection: 'column',
  flex: '1 0 auto',
  minWidth: 0,
})

// ProseMirror editor layout. In the collapsed (single-line) state the left
// padding reserves room for the `[+]` button overlay (button width + its left
// offset + a gap) and the right padding reserves room for the action cluster
// (Interrupt + Send), so typed text never underlaps either. In the expanded
// state the `[+]` and actions sit on their own bottom row, so the text area
// drops to the normal small padding and uses the box's full width.
globalStyle(`${editorWrapper} .ProseMirror`, {
  'flex': '1 0 auto',
  'padding': 'var(--space-1) var(--editor-right-pad, 96px) var(--space-1) var(--editor-left-pad)',
  'outline': 'none',
  'minHeight': '20px',
  'whiteSpace': 'pre-wrap',
  'wordWrap': 'break-word',
  // Animate the horizontal padding as the layout mode flips. The buttons are
  // anchored at bottom:var(--space-1) in both states, so they ride the bottom
  // edge smoothly as the box animates.
  '@media': {
    '(prefers-reduced-motion: no-preference)': {
      transition: 'padding var(--transition)',
    },
  },
})

// Expanded state: controls drop to the bottom row, so the text area spans the
// full width with just the standard box padding.
globalStyle(`${container}[data-expanded] ${editorWrapper} .ProseMirror`, {
  // A form sets `--editor-field-pad` around the editor, so that its text stands below the text of the other fields.
  padding: 'var(--space-1) var(--editor-field-pad, var(--space-2))',
})

// Expanded state: reserve the button row on the ROW, not inside the scroll box.
// `editorWrapper` scrolls and clips at its padding edge, so padding on its
// scrolled child (the ProseMirror) only adds blank space at the END of the
// document -- scrolled up, the text runs under the buttons and the separator is
// drawn across it. The row is not a scroll container, so its padding-bottom
// takes that strip out of the scrollport instead.
//
// The reservation is: gap above separator (space-1) + separator + gap below
// separator to the row (space-1) + the row's height + bottom offset (space-1).
//
// The height is the MEASURED one (--editor-actions-h, written by
// MarkdownEditor.tsx from a ResizeObserver), not a fixed button height. The row
// is an absolutely positioned overlay anchored to the bottom edge, so a
// reservation shorter than the row does not grow the box -- the row grows
// upward over the text instead, and its opaque background hides the bottom of
// the editor line. A control request whose actions wrap to two lines (Claude's
// ExitPlanMode puts a column of approval switches beside Approve) does exactly
// that. The fallback covers the frames before the first measurement.
globalStyle(`${container}[data-expanded][data-footer] ${editorRow}`, {
  paddingBottom: 'calc(var(--editor-actions-h, var(--editor-btn-h)) + var(--space-1) * 3)',
})

// The question and a long custom reply scroll independently. The editor
// row must still fit one line and the full height of the wrapped actions.
const replyRow = `${container}:not([data-input-hidden]) > ${controlBanner} ~ ${editorRow}`
globalStyle(replyRow, {
  flex: '0 1 auto',
  flexDirection: 'column',
  alignItems: 'stretch',
  minHeight: `calc(${composerLine} + var(--editor-actions-h, var(--editor-btn-h)) + var(--space-1) * 3)`,
})
globalStyle(`${replyRow} > ${editorWrapper}`, { flex: '0 1 auto' })

// Native request controls replace the text input. Keep the mounted editor's draft and reserve only the actions.
globalStyle(`${container}[data-input-hidden] ${editorWrapper}`, {
  display: 'none',
})
globalStyle(`${container}[data-input-hidden] ${editorSeparator}`, {
  display: 'none',
})
globalStyle(`${container}[data-input-hidden] ${editorRow}`, {
  flex: 'none',
  minHeight: 'calc(var(--editor-actions-h, var(--editor-btn-h)) + var(--space-1) * 2)',
  paddingBottom: 0,
})

// The caret at the boundary of an inline code span (see createCodeSpanCaretPlugin). It
// replaces the native caret, so it shows only while the editor has the focus. A border
// and not a background, because forced colors keep the color of a border.
const caretBlink = keyframes({
  '0%, 50%': { opacity: 1 },
  '50.01%, 100%': { opacity: 0 },
})
globalStyle(`${editorWrapper} .code-span-caret`, {
  'display': 'none',
  'position': 'absolute',
  'borderLeft': '1px solid currentColor',
  'pointerEvents': 'none',
  '@media': {
    '(prefers-reduced-motion: no-preference)': {
      animation: `${caretBlink} 1s infinite`,
    },
  },
  // Only WebKit knows this font. Its native caret is two pixels wide.
  '@supports': {
    '(font: -apple-system-body)': {
      borderLeftWidth: '2px',
    },
  },
})
globalStyle(`${editorWrapper} > .milkdown[data-code-span-caret] > .ProseMirror-focused`, {
  caretColor: 'transparent',
})
globalStyle(`${editorWrapper} > .milkdown[data-code-span-caret] > .ProseMirror-focused ~ .code-span-caret`, {
  display: 'block',
})

// Code blocks: move scroll to <code> so the language label stays fixed.
globalStyle(`${editorWrapper} .ProseMirror pre`, codeBlockPre('visible'))
globalStyle(`${editorWrapper} .ProseMirror pre code`, codeBlockCode)

// Code block language label -- absolutely positioned at top-right of <pre>
globalStyle(`${editorWrapper} .ProseMirror pre .code-lang-label`, {
  position: 'absolute',
  right: '4px',
  top: '4px',
  fontSize: 'var(--text-8)',
  color: 'var(--faint-foreground)',
  cursor: 'pointer',
  padding: '1px 4px',
  borderRadius: 'var(--radius-small)',
  userSelect: 'none',
  zIndex: 1,
})

globalStyle(`${editorWrapper} .ProseMirror pre .code-lang-label:hover`, {
  backgroundColor: 'var(--card)',
  color: 'var(--muted-foreground)',
})

// Syntax highlighting in editor code blocks (see createCodeHighlightPlugin):
// each token decoration carries a shared style class whose rule sets the
// --hls-light / --hls-dark CSS variables (color only -- the wrapper owns the bg).
codeSurface(`${editorWrapper} .ProseMirror pre`, 'block', [
  { suffix: ' .syntax-token' },
])

// Task list checkboxes (ProseMirror-specific)
globalStyle(`${editorWrapper} .ProseMirror li[data-checked]`, {
  listStyle: 'none',
  position: 'relative',
  marginLeft: '-20px',
  paddingLeft: '20px',
})

globalStyle(`${editorWrapper} .ProseMirror li[data-checked]::before`, {
  position: 'absolute',
  left: 0,
  top: '2px',
})

globalStyle(`${editorWrapper} .ProseMirror li[data-checked="true"]::before`, {
  content: '"\\2611"',
  color: 'var(--primary)',
})

globalStyle(`${editorWrapper} .ProseMirror li[data-checked="false"]::before`, {
  content: '"\\2610"',
  color: 'var(--muted-foreground)',
})

globalStyle(`${editorWrapper} .ProseMirror .placeholder`, {
  color: 'var(--faint-foreground)',
  position: 'absolute',
  pointerEvents: 'none',
})

// Placeholder for empty editor
globalStyle(`${editorWrapper} .ProseMirror p.is-editor-empty:first-child::before`, {
  content: 'attr(data-placeholder)',
  color: 'var(--faint-foreground)',
  pointerEvents: 'none',
  float: 'left',
  height: 0,
})
