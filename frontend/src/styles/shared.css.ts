import { globalStyle, style } from '@vanilla-extract/css'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { declareAppLayers } from '~/styles/layers'
import { breakpoints, composerContainer, iconButtonHover } from '~/styles/tokens'

const layers = declareAppLayers()

/**
 * Removes what the browser and Oat paint on a control: the UA button
 * appearance, its font and its border, and Oat's solid primary pill.
 *
 * The reset sits in the `reset` LAYER, and that is what makes it safe to
 * compose. An unlayered declaration beats a layered one whatever the
 * specificity, and whatever the stylesheet order, so a class that composes this
 * one keeps every property that it declares itself. Unlayered, the two rules
 * tie -- one class each -- and the winner is then decided by which stylesheet
 * the bundler emits last. `axisChip` in
 * `~/components/chat/composer/composer.css.ts` lost that race: `all: unset`
 * erased its own `font-size`, `line-height` and `white-space`, and the chip
 * rendered at the ambient 16px with no ellipsis.
 *
 * The layer still beats Oat, whose button rule sits in Oat's `base` layer, and
 * it beats the UA sheet, which every author declaration outranks.
 */
export const controlReset = style({
  '@layer': {
    [layers.reset]: { all: 'unset' },
  },
})

/**
 * The surface every FIELD TRIGGER shares: a button that sits where a form
 * control would and opens a menu.
 *
 * Three carry it -- the directory picker's drive selector, the new-agent
 * dialog's provider selector, and Preferences' phone-band section picker --
 * and the repo's own conventions name the last two together as the shape to
 * follow. Two of them render in the same dialog, so a divergence in the
 * border, the radius or the focus ring is visible side by side. The `menu`
 * rule already diverged once between them.
 *
 * ONLY what all three share. A call site composes this and adds its own
 * padding, gap, width and alignment, which is why the base sets none of them:
 * no call site overrides a property this declares, so the composition needs no
 * ordering rule to be correct.
 */
export const fieldTrigger = style({
  display: 'flex',
  alignItems: 'center',
  fontSize: 'var(--text-7)',
  lineHeight: 'var(--leading-normal)',
  backgroundColor: 'var(--background)',
  color: 'var(--foreground)',
  border: '1px solid var(--input)',
  borderRadius: 'var(--radius-medium)',
  transition: 'border-color var(--transition-fast), box-shadow var(--transition-fast)',
  selectors: {
    '&:focus-visible': {
      outline: 'none',
      borderColor: 'var(--ring)',
      boxShadow: `0 0 0 ${DESIGN_TOKENS.focus.inputHaloWidthPx}px rgb(from var(--ring) r g b / ${DESIGN_TOKENS.focus.inputHaloAlpha})`,
    },
  },
})

/** The chevron that marks a {@link fieldTrigger} as opening something. */
export const fieldTriggerChevron = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

/** Full-width form-field menu trigger shared by dialog pickers. */
export const fullWidthFieldTrigger = style([
  fieldTrigger,
  {
    justifyContent: 'space-between',
    gap: 'var(--space-2)',
    width: '100%',
    padding: 'var(--space-2) var(--space-3)',
    textAlign: 'left',
    selectors: {
      '&:hover:not(:disabled)': {
        borderColor: 'var(--muted-foreground)',
      },
    },
  },
])

/**
 * The small muted button that opens something: the composer's status-bar chips
 * (branch, model, effort, mode) and the info cluster beside them (the
 * context-usage trigger, the copy buttons inside its card).
 *
 * They sit next to each other in the same bar, so a divergence in radius, hover
 * colour, or resting colour is immediately visible. Each composer takes this
 * base and adds only what genuinely differs: its padding, its font size, and
 * whether it centres its content.
 */
export const chipBase = style([
  controlReset,
  {
    boxSizing: 'border-box',
    display: 'inline-flex',
    alignItems: 'center',
    cursor: 'pointer',
    borderRadius: 'var(--radius-small)',
    color: 'var(--muted-foreground)',
    selectors: {
      '&:hover': iconButtonHover,
    },
  },
])

export const errorText = style({
  color: 'var(--danger-text)',
  fontSize: 'var(--text-7)',
})

export const successText = style({
  color: 'var(--success-text)',
  fontSize: 'var(--text-7)',
})

export const warningText = style({
  color: 'var(--warning-text)',
  fontSize: 'var(--text-7)',
})

/** A warning that stays until its cause ends, or before an action that loses something. */
export const warningBanner = style({
  margin: 0,
  padding: 'var(--space-2) var(--space-3)',
  fontSize: 'var(--text-7)',
  lineHeight: 1.45,
  color: 'var(--warning-text)',
  backgroundColor: 'var(--lm-warning-subtle)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
})

export const emptyState = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  padding: 'var(--space-6)',
  color: 'var(--faint-foreground)',
  fontSize: 'var(--text-7)',
  fontStyle: 'italic',
})

/**
 * A label that stays on ONE line. The browser clips horizontal overflow at the
 * right edge and marks it with an ellipsis.
 *
 * `min-width: 0` is what lets a flex item shrink below the width of its own
 * text. Without it the item keeps its content width, the row grows instead, and
 * the ellipsis never appears -- the container scrolls sideways.
 *
 * Clip the inline axis only. A compact caller can use a line box that is
 * shorter than the font ink. Hidden vertical overflow then cuts off descenders.
 * `overflow-x: hidden` cannot pair with visible vertical overflow because CSS
 * computes the latter to `auto`. `clip` keeps the two axes independent.
 *
 * Clipping hides text, so the full string needs another route to the reader.
 * Pair this with `<Tooltip showWhen="clipped">`, which shows the tooltip only
 * while the label is actually clipped. `ClippedText` in
 * `~/components/common/ClippedText` pairs the two, and is what a caller should
 * reach for.
 *
 * Take this style directly in these four cases only, and record which one
 * applies at the site:
 * 1. The label is not a plain string. It is arbitrary JSX, or it must hold a
 *    child element such as a link.
 * 2. A tooltip cannot fire. The label sits under a `disabled` ancestor, which
 *    receives no pointer events, or it is a drag image.
 * 3. The rule must reach an element that `ClippedText` does not render -- a
 *    `globalStyle` on a class that a rehype plugin emits, for example.
 * 4. The label sits inside an interactive control wrapped in
 *    `<Tooltip showWhen="clipped">`, so hover and keyboard focus on the whole
 *    control open the tooltip while the inner label clips.
 *
 * A caller that renders through `ClippedText` must NOT compose this style into
 * the class it passes. The component already applies it, and a second owner
 * makes the removal of either one invisible.
 */
export const clippedText = style({
  minWidth: 0,
  overflowX: 'clip',
  overflowY: 'visible',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

/**
 * The small round status light that a sidebar row carries at its right end.
 *
 * Shape only. Each section supplies its own palette, because the states differ:
 * a worker is connected or disconnected, a background task is queued, running,
 * succeeded, failed, or stopped. The SHAPE is shared so that the two sections
 * read as one vocabulary rather than as two similar dots that drift apart.
 */
export const statusDot = style({
  width: 8,
  height: 8,
  borderRadius: '50%',
  flexShrink: 0,
})

// Menu utilities

export const dangerMenuItem = style({
  color: 'var(--danger-text)',
  selectors: {
    '&:is(:hover, :focus, [data-highlighted="true"]):not(:disabled, [aria-disabled="true"])': {
      background: 'var(--danger)',
      color: 'var(--danger-foreground)',
    },
  },
})

/**
 * A menu item that OPENS A SUBMENU: its label at one end, its chevron at the
 * other.
 *
 * Shared because every submenu trigger in the app is this same shape -- the
 * composer's `[+]` groups, the sidebar's section menu, the workspace row menu.
 * It lived in the composer's own stylesheet while the sidebar's copy carried a
 * `class="sub-trigger"` that matched no rule at all, so one surface was styled
 * and the other silently was not.
 */
export const menuSubTrigger = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  width: '100%',
})

/**
 * The leading half of a submenu trigger, for an item whose label carries an
 * icon (the branch item). `menuSubTrigger` pushes its two children apart, so
 * the icon and the text need one box between them or the chevron separates
 * them instead.
 */
export const menuSubTriggerLabel = style([
  clippedText,
  {
    display: 'inline-flex',
    alignItems: 'center',
    gap: 'var(--space-2)',
    flex: '1 1 auto',
  },
])

/**
 * Shared section-header typography properties spread into sidebar pane headers,
 * menu group headers, and panel section labels so weight, size, tracking, and
 * color stay uniform across the app.
 */
export const overlineProperties = {
  fontSize: 'var(--text-section-header)',
  fontWeight: 'var(--font-bold)',
  letterSpacing: DESIGN_TOKENS.typography.tracking.sectionHeader,
  color: 'var(--muted-foreground)',
} as const

/**
 * The inset and the text of an alert inside a dialog. A dialog can stack two
 * alerts, and these shared values keep their edges and their text aligned.
 */
export const dialogAlertPadding = 'var(--space-3) var(--space-4)'
export const dialogAlertTextProperties = {
  fontSize: 'var(--text-7)',
  lineHeight: 'var(--leading-normal)',
} as const

/** The bulleted list inside such an alert. */
export const dialogAlertList = style({
  margin: 0,
  paddingInlineStart: 'var(--space-4)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})

// Oat gives each item a margin, which would add to the gap of the list.
globalStyle(`${dialogAlertList} > li`, {
  margin: 0,
})

export const menuSectionHeader = style({
  ...overlineProperties,
  padding: '3px 9px 2px',
})

export const menuItemContent = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flex: '1 1 auto',
  width: '100%',
  minWidth: 0,
})

/**
 * The slot at the RIGHT end of a menu item: a short note that the row keeps
 * whole while the label beside it clips.
 *
 * Two kinds of note go in it -- a keyboard shortcut, and the age of the thing
 * the row names. It is named for the SLOT rather than for either one, because a
 * class called `menuItemShortcut` on a timestamp makes every reader decide
 * which meaning applies.
 *
 * `flex-shrink: 0` is the whole point. The label takes the squeeze and ends in
 * an ellipsis; the note stays readable at any label length.
 */
export const menuItemDetail = style({
  marginLeft: 'auto',
  flexShrink: 0,
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-chrome)',
  letterSpacing: '0.02em',
  whiteSpace: 'nowrap',
})

globalStyle(
  `[role^="menuitem"]:is(:hover, :focus, [data-highlighted="true"]):not(:disabled, [aria-disabled="true"]) .${menuItemDetail}`,
  {
    color: 'var(--primary-foreground)',
    opacity: 0.82,
  },
)

globalStyle(
  `.${dangerMenuItem}:is(:hover, :focus, [data-highlighted="true"]):not(:disabled, [aria-disabled="true"]) .${menuItemDetail}`,
  {
    color: 'var(--danger-foreground)',
    opacity: 0.82,
  },
)

// Layout utilities

export const inlineFlex = style({
  display: 'inline-flex',
})

export const centeredFull = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  height: '100%',
})

export const heightFull = style({
  height: '100%',
})

/**
 * The full-page card surface: Oat's `card` fill, border and radius,
 * plus the one width every centered full-page card uses. Composes Oat's
 * `card` as a plain class name (vanilla-extract accepts one in a style
 * list), the same mechanic as `floatingCardSurface` in
 * `~/styles/popover.css.ts`.
 */
export const pageCard = style([
  'card',
  { width: '480px' },
])

/**
 * Painted nowhere, still in the document and still reachable by anything that
 * reads the page.
 *
 * NOT `display: none` and NOT `visibility: hidden`. Both take the element out
 * of the layout entirely, and everything that walks the RENDERED page then
 * stops seeing it. Three callers depend on exactly that difference:
 *
 *   - The `autocomplete="username"` hint a re-authentication form owes a
 *     password manager, so it knows which saved credential to fill (see
 *     `ElevateForm`). A manager that walks the rendered fields skips a field
 *     with no box.
 *   - The description a `<Tooltip>` leaves beside a DISABLED control. A
 *     disabled element dispatches no pointer event and takes no focus, so the
 *     tooltip itself can never open there, and this is what a screen reader
 *     reads instead.
 *   - The plain-text copy of a widget whose visual DOM reads as meaningless
 *     text -- the thinking odometer's stack of 0-9 strips.
 *
 * `position: absolute` keeps it out of flow, so it is not a flex or grid item
 * and cannot open a gap in the row it sits in.
 *
 * Whether a screen reader announces it is the CALLER's to decide. A field
 * nobody types into adds `aria-hidden`; a description that exists FOR a
 * screen reader must not.
 */
export const srOnly = style({
  position: 'absolute',
  width: '1px',
  height: '1px',
  padding: 0,
  margin: '-1px',
  overflow: 'hidden',
  clipPath: 'inset(50%)',
  whiteSpace: 'nowrap',
  border: 0,
})

/**
 * Hides the word beside an icon once the COMPOSER is narrow, so a control
 * shrinks to its icon there.
 *
 * A CONTAINER query, not a viewport one. The composer lives inside a resizable
 * tile and a floating window, and either can be a small fraction of the
 * viewport, so a viewport query answers a question about the wrong box: a 260px
 * composer on a 1200px display kept rendering three full words, which crowded
 * the `[+]` button and drove the collapsed text width to zero.
 *
 * ONE declaration for every such label, because the composer's action cluster
 * and the input queue's row actions sit in the same column. Two copies of the
 * threshold let them collapse to icons at two different widths.
 *
 * A control that composes this MUST give its name to a `<Tooltip ariaLabel>`.
 * `display: none` reaches neither a screen reader nor a by-name lookup, so the
 * hidden word is not a name. The one action whose icon cannot speak for
 * itself -- Steer -- therefore does NOT compose this; see `steerAction` in
 * `~/components/chat/AgentInputQueue.css.ts`.
 */
export const hideInNarrowComposer = style({
  '@container': {
    [`${composerContainer} (max-width: ${breakpoints.sm - 1}px)`]: {
      display: 'none',
    },
  },
})
