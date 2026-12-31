import { globalStyle, style } from '@vanilla-extract/css'
import { compactControlHeight, compactControlProperties } from './CompactControl.css'

/** One content-sized control with one outer border. */
export const pillGroup = style({
  position: 'relative',
  isolation: 'isolate',
  display: 'inline-flex',
  width: 'max-content',
  maxWidth: '100%',
  gap: 0,
  overflow: 'hidden',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
})

/** Dim a group that refuses all changes. */
export const pillGroupDisabled = style({
  opacity: 0.55,
})

/** Quiet neutral selection tone for secondary utility chrome (e.g. launcher footer). */
export const pillGroupSubtle = style({})

/** Metrics that the real buttons and their visual copies share. */
const pillOptionLayout = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  gap: '6px',
  minWidth: 0,
  flexShrink: 1,
  padding: 'var(--space-2) var(--space-3)',
  border: 0,
  borderRadius: 0,
  fontSize: 'var(--text-7)',
  lineHeight: 'var(--leading-normal)',
  fontWeight: 'var(--font-normal)',
  // A `<button>` carries its own font-family from the UA stylesheet, so it does
  // NOT inherit one. Oat sets `--font-sans` on `body` and on the other form
  // controls, never on `button`, so without this the real radios render in the
  // UA control font while their `<span>` copies render in the user's UI font.
  // The two rows then lay out to different widths, and the moving fill lands
  // off the option boundary it is clipped to.
  fontFamily: 'inherit',
  // Center wrapped lines in both the button and its selection copy.
  textAlign: 'center',
  whiteSpace: 'normal',
  overflowWrap: 'anywhere',
})

/** Compact metrics for both the real radios and their visual copies. */
export const pillOptionSmall = style(compactControlProperties)

/** Compact icon-only pill metrics matching `compactControlHeight` minus the group's 2px border. */
export const pillOptionSmallIcon = style({
  padding: 'var(--space-1) var(--space-2)',
  minHeight: `calc(${compactControlHeight} - 2px)`,
})

/** Extra-compact metrics for tight toolbars (24px total height with the group's 2px border). */
export const pillOptionXs = style({
  padding: '2px var(--space-2)',
  fontSize: 'var(--text-8)',
  minHeight: '22px',
})

/** Extra-compact icon-only pill metrics (24px total height with the group's 2px border). */
export const pillOptionXsIcon = style({
  padding: '2px 5px',
  minHeight: '22px',
})

/** Shape and behavior for each real radio. */
export const pillOption = style([
  pillOptionLayout,
  {
    position: 'relative',
    zIndex: 1,
    backgroundColor: 'transparent',
    color: 'var(--muted-foreground)',
    opacity: 1,
    cursor: 'pointer',
    transitionProperty: 'none',
    selectors: {
      '&:hover:not(:disabled):not([aria-disabled="true"]):not([aria-checked="true"])': {
        backgroundColor: 'var(--accent)',
        color: 'var(--foreground)',
      },
      '&:active:not(:disabled):not([aria-disabled="true"]):not([aria-checked="true"])': {
        transform: 'none',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
      '&:disabled': {
        cursor: 'default',
      },
    },
  },
])

/** Keep each boundary visible between adjacent segments. */
export const pillOptionSeparated = style({
  borderInlineStart: '1px solid var(--border)',
})

/** Dim an unavailable option that is not selected. */
export const pillOptionDimmed = style({
  opacity: 0.55,
})

/** Mark an option that can receive focus but refuses selection. */
export const pillOptionUnavailable = style({
  cursor: 'not-allowed',
})

/** Paint the complete selected state when the sliding layers are unavailable. */
export const pillOptionActive = style({
  'backgroundColor': 'var(--primary)',
  'color': 'var(--primary-foreground)',
  'selectors': {
    '&:hover:not(:disabled):not([aria-disabled="true"])': {
      backgroundColor: 'var(--primary)',
      color: 'var(--primary-foreground)',
    },
    '&:focus-visible': {
      outlineColor: 'var(--primary-foreground)',
    },
  },
  '@media': {
    '(forced-colors: active)': {
      forcedColorAdjust: 'none',
      backgroundColor: 'Highlight',
      color: 'HighlightText',
      selectors: {
        '&:hover:not(:disabled):not([aria-disabled="true"])': {
          backgroundColor: 'Highlight',
          color: 'HighlightText',
        },
        '&:focus-visible': {
          outlineColor: 'HighlightText',
        },
      },
    },
  },
})

/** Mark the selected target after the fill reaches it. */
export const pillOptionSelectedTarget = style({
  'boxShadow': 'inset 0 0 0 2px var(--primary)',
  'selectors': {
    '&:focus-visible': {
      boxShadow: 'inset 0 0 0 4px var(--primary)',
      outlineColor: 'var(--primary-foreground)',
    },
  },
  '@media': {
    '(forced-colors: active)': {
      boxShadow: 'inset 0 0 0 2px Highlight',
      selectors: {
        '&:focus-visible': {
          boxShadow: 'inset 0 0 0 4px Highlight',
          outlineColor: 'HighlightText',
        },
      },
    },
  },
})

const selectionWindow = style({
  position: 'absolute',
  inset: 0,
  clipPath: 'inset(0 var(--pill-selection-right) 0 var(--pill-selection-left))',
  pointerEvents: 'none',
  transitionProperty: 'none',
})

/** The moving primary background. The real selected button remains outlined. */
export const selectionFill = style([
  selectionWindow,
  {
    'zIndex': 0,
    'backgroundColor': 'var(--primary)',
    '@media': {
      '(forced-colors: active)': {
        forcedColorAdjust: 'none',
        backgroundColor: 'Highlight',
      },
    },
  },
])

/** Active-color label copies that move with the primary background. */
export const selectionLabels = style([
  selectionWindow,
  {
    'zIndex': 2,
    'display': 'flex',
    'color': 'var(--primary-foreground)',
    '@media': {
      '(forced-colors: active)': {
        forcedColorAdjust: 'none',
        color: 'HighlightText',
      },
    },
  },
])

/**
 * One label copy. It has the exact metrics of its real radio, and renders the
 * same content -- the label text, or the icon an icon-only option draws.
 *
 * The content is real children rather than a `content: attr(data-label)`
 * pseudo-element. `attr()` can only reproduce a STRING, so an icon option had
 * no copy at all, and the copy is what paints the label once the fill slides
 * under it.
 */
export const selectionLabel = style([
  pillOptionLayout,
  {
    backgroundColor: 'transparent',
    color: 'inherit',
  },
])

/** Slide both clipped layers after the first valid measurement. */
export const selectionWindowMoves = style({
  'transition': 'clip-path var(--transition)',
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      transitionProperty: 'none',
    },
  },
})

globalStyle(`${pillGroupSubtle} ${pillOption}:hover:not(:disabled):not([aria-disabled="true"]):not([aria-checked="true"])`, {
  backgroundColor: 'var(--faint)',
  color: 'var(--foreground)',
})

globalStyle(`${pillGroupSubtle} ${selectionFill}`, {
  backgroundColor: 'var(--accent)',
})

globalStyle(`${pillGroupSubtle} ${selectionLabels}`, {
  color: 'var(--accent-foreground)',
})

globalStyle(`${pillGroupSubtle} ${pillOptionActive}`, {
  backgroundColor: 'var(--accent)',
  color: 'var(--accent-foreground)',
})

globalStyle(`${pillGroupSubtle} ${pillOptionActive}:hover:not(:disabled):not([aria-disabled="true"])`, {
  backgroundColor: 'var(--accent)',
  color: 'var(--accent-foreground)',
})

globalStyle(`${pillGroupSubtle} ${pillOptionSelectedTarget}`, {
  boxShadow: 'none',
})

globalStyle(`${pillGroupSubtle} ${pillOptionSelectedTarget}:focus-visible`, {
  boxShadow: 'none',
  outlineColor: 'var(--ring)',
})
