import { globalStyle, style } from '@vanilla-extract/css'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { split } from '~/components/common/splitButton.css'
import { clippedText } from '~/styles/shared.css'
import { SLIDE_PANEL_DURATION_MS, SLIDE_PANEL_EASING, slidePanelTransition } from '~/styles/slidePanel'
import { sidebarActionRight, sidebarRowInsetRight } from '~/styles/tokens'

const titleLineHeight = '18px'

export const panel = style({
  'position': 'relative',
  'flexShrink': 0,
  'overflow': 'clip',
  'transition': `height ${SLIDE_PANEL_DURATION_MS}ms ${SLIDE_PANEL_EASING}`,
  '::after': {
    content: '""',
    position: 'absolute',
    insetInline: 0,
    bottom: 0,
    height: '1px',
    backgroundColor: 'var(--border)',
    pointerEvents: 'none',
  },
  '@media': {
    '(prefers-reduced-motion: reduce)': { transition: 'none' },
  },
})

export const viewport = style({
  'height': '100%',
  'overflowY': 'auto',
  'overscrollBehavior': 'contain',
  'transform': 'translateY(calc(-1 * var(--space-4)))',
  'transition': slidePanelTransition(),
  'selectors': {
    '&[data-open="true"]': { transform: 'none' },
  },
  '@media': {
    '(prefers-reduced-motion: reduce)': { transition: 'none' },
  },
})

const rowGap = '1px'
export const list = style({
  position: 'relative',
  isolation: 'isolate',
  display: 'flex',
  flexDirection: 'column',
  gap: rowGap,
  padding: `var(--space-1) ${sidebarRowInsetRight} var(--space-1) var(--overlay-inset)`,
})

export const row = style({
  'position': 'relative',
  'display': 'flex',
  // The answers of a request stand in a line of their own.
  'flexWrap': 'wrap',
  'alignItems': 'flex-start',
  'backgroundColor': 'var(--card)',
  'borderRadius': 'var(--radius-pill)',
  'selectors': {
    // A divider between two entries, in the gap of the list.
    '& + &::before': {
      content: '""',
      position: 'absolute',
      insetInline: 0,
      top: '-1px',
      height: '1px',
      backgroundColor: 'var(--border)',
      pointerEvents: 'none',
    },
  },
  '@media': {
    '(hover: hover)': {
      selectors: {
        '&:hover': { backgroundColor: 'var(--sidebar-hover)' },
      },
    },
  },
})

export const request = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  flexBasis: '100%',
  minWidth: 0,
  // The left edge of the icon, and the right edge of the age.
  padding: '0 var(--space-1) var(--space-2)',
})

export const subjectFrame = style({ position: 'relative', minWidth: 0 })

/** What an answer approves. An entry with more than three lines offers **Review…** in place of the approval. */
export const subject = style({
  display: '-webkit-box',
  WebkitBoxOrient: 'vertical',
  WebkitLineClamp: 3,
  overflow: 'hidden',
  overflowWrap: 'anywhere',
  whiteSpace: 'pre-wrap',
  padding: '2px var(--space-1)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--muted)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
})

export const code = style({
  fontFamily: 'var(--font-mono)',
  lineHeight: 1.45,
})

/** Ten characters in the font of the box. Their width changes with the font. */
export const probe = style({
  position: 'absolute',
  width: '10ch',
  height: '1px',
  visibility: 'hidden',
  pointerEvents: 'none',
  fontSize: 'var(--text-8)',
})

export const codeProbe = style([probe, code])

export const entryTitle = style({
  fontWeight: 'var(--font-semibold)',
})

/** A sentence of the program or of LeapMux below the text of the agent. Its font tells the two apart. */
export const approvalNote = style({
  fontFamily: 'var(--font-sans)',
})

/** Why the user must look at a question, in place of its text. */
export const questionNote = style({
  color: 'var(--warning-text)',
})

/** A word in the color of a warning, such as "Bypass". */
export const warningWord = style({ color: 'var(--warning-text)' })

/** "Only if" before a condition. A command cannot have its font. */
export const commandLabel = style([approvalNote, { color: 'var(--muted-foreground)' }])

/** A sentence of LeapMux in the place of a box. */
export const sentence = style({ fontSize: 'var(--text-8)', color: 'var(--foreground)' })

/** A line below the box that says what else there is. */
export const below = style({ fontSize: 'var(--text-8)', lineHeight: '16px', color: 'var(--sidebar-meta)' })

/** What starts an Automation of an agent, its permissions, and the way to its whole content. */
export const newsLine = style({
  display: 'flex',
  alignItems: 'baseline',
  minWidth: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
})

/** Several events can take more room than the line has. The permissions always show. */
export const newsStart = style([clippedText, { minWidth: 0 }])
export const newsPermissions = style({ flexShrink: 0, whiteSpace: 'pre' })

/** A button that looks like a text, because it changes nothing. */
export const reviewLink = style({
  'flexShrink': 0,
  'marginInlineStart': 'auto',
  'paddingBlock': '2px',
  'paddingInline': 'var(--space-2) 0',
  'border': 'none',
  'background': 'transparent',
  'color': 'var(--primary)',
  'fontSize': 'var(--text-8)',
  'fontWeight': 'var(--font-normal)',
  'cursor': 'pointer',
  ':focus-visible': { outline: '2px solid var(--sidebar-focus)', outlineOffset: '-2px' },
  '@media': {
    '(hover: hover)': { selectors: { '&:hover': { textDecoration: 'underline' } } },
    // It takes the room of the lines beside it, so the line keeps its height.
    '(pointer: coarse)': { minHeight: '36px', marginBlock: '-8px' },
  },
})

globalStyle(`${row}:hover ${subject}`, {
  '@media': {
    // The colour of the box would be the one of the hovered row.
    '(hover: hover)': { backgroundColor: 'var(--sidebar-selected)' },
  },
})

export const actions = style([actionsFooter, {
  alignItems: 'center',
  gap: 'var(--space-1)',
}])

/** In a narrow sidebar, both answers go to the next line together, and the approval stays at the right edge. */
export const answers = style({ display: 'flex', alignItems: 'center', gap: 'var(--space-1)' })

export const action = style({
  'padding': '1px var(--space-2)',
  'minHeight': '24px',
  'fontSize': 'var(--text-8)',
  'whiteSpace': 'nowrap',
  '@media': {
    '(pointer: coarse)': { minHeight: '36px' },
  },
})

/** A long name fits beside the snooze and the approval at the default width of the sidebar. */
export const longAction = style({ paddingInline: 'var(--space-1)' })

/** The snooze is no answer, so it stands at the other end of the row. */
export const splitStart = style([split, { marginInlineEnd: 'auto' }])
/** A button that shows an icon and no words. */
export const iconAction = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  paddingInline: 'var(--space-1)',
  minWidth: '28px',
})

export const open = style({
  'display': 'grid',
  'flex': 1,
  'width': '100%',
  'gridTemplateColumns': 'auto minmax(0, 1fr)',
  // The dismiss button extends into the padding without separating the two lines.
  'gridTemplateRows': `${titleLineHeight} auto`,
  'gap': '0 var(--space-1)',
  'fontWeight': 'var(--font-normal)',
  'padding': `var(--space-1) ${sidebarActionRight} var(--space-1) var(--space-1)`,
  'margin': 0,
  'borderRadius': 'var(--radius-pill)',
  'cursor': 'pointer',
  'minWidth': 0,
  'textAlign': 'left',
  'background': 'transparent',
  'border': 'none',
  'color': 'var(--sidebar-text)',
  'selectors': {
    '&:focus-visible': {
      outline: '2px solid var(--sidebar-focus)',
      outlineOffset: '-2px',
    },
  },
  '@media': {
    '(pointer: coarse)': { paddingTop: 'var(--space-2)' },
  },
})

export const rowDetails = style([open, { cursor: 'inherit' }])
export const jumpToTab = style({ marginInlineStart: 'auto', marginInlineEnd: 'var(--space-1)', marginBlockEnd: 'var(--space-1)' })

export const symbol = style({
  gridColumn: 1,
  gridRow: 1,
  alignSelf: 'center',
  display: 'flex',
})

export const title = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  gridColumn: 2,
  gridRow: 1,
  fontSize: 'var(--text-chrome)',
  letterSpacing: 'var(--tracking-chrome)',
  lineHeight: titleLineHeight,
  fontWeight: 'var(--font-medium)',
})

export const age = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
  marginLeft: 'auto',
  fontSize: 'var(--text-section-header)',
  color: 'var(--sidebar-meta)',
  fontWeight: 'var(--font-normal)',
})

export const label = clippedText
/** It has a class of its own, because the color of the entry belongs to it and not to the text beside it. */
export const reason = style([clippedText, { minWidth: 0 }])

/**
 * The part of the line below the title that counts more: the title of a prompt, or the level where an entry goes. It
 * shows completely as long as it fits alone.
 */
export const holds = style({ flexShrink: 0, maxWidth: 'calc(100% - var(--space-1))' })

/** The other part of the line, with the dot between them. It gets shorter first, down to nothing. */
export const yields = style({
  display: 'flex',
  gap: 'var(--space-1)',
  minWidth: 0,
  overflowX: 'clip',
})
export const subtitle = style({
  display: 'flex',
  gap: 'var(--space-1)',
  // Only the title stands beside the icon. Everything below it starts at the edge of the icon.
  gridColumn: '1 / -1',
  gridRow: 2,
  fontSize: 'var(--text-8)',
  lineHeight: '16px',
  color: 'var(--sidebar-meta)',
})

for (const [tier, color] of Object.entries({ action: 'var(--warning-text)', question: 'var(--warning-text)', warning: 'var(--warning-text)', news: 'var(--primary)', error: 'var(--danger-text)', ready: 'var(--success-text)' })) {
  globalStyle(`${row}[data-tier="${tier}"] ${symbol}, ${row}[data-tier="${tier}"] ${reason}`, { color })
}

export const dismissAction = style({
  'display': 'flex',
  'marginRight': sidebarActionRight,
  'marginTop': `calc(var(--space-1) + (${titleLineHeight} - 24px) / 2)`,
  '@media': {
    '(pointer: coarse)': { marginTop: `calc(var(--space-2) + (${titleLineHeight} - 32px) / 2)` },
  },
})

// The line below the title goes on under the button, which stands beside the title only.
globalStyle(`${row}:has(> ${dismissAction}) ${subtitle}`, {
  'marginInlineEnd': `calc(-24px - ${sidebarActionRight})`,
  '@media': {
    '(pointer: coarse)': { marginInlineEnd: `calc(-32px - ${sidebarActionRight})` },
  },
})

globalStyle(`${dismissAction} button`, {
  '@media': {
    '(pointer: coarse)': { width: '32px', height: '32px' },
  },
})

export const footer = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
})
// Exits remain visible without contributing to the new panel height.
globalStyle(`${list} > [inert]`, {
  position: 'absolute',
  left: 'var(--overlay-inset)',
  right: sidebarRowInsetRight,
  top: 0,
  pointerEvents: 'none',
})
globalStyle(`${footer}[inert]`, {
  top: `calc(100% - var(--space-1) + ${rowGap})`,
})

export const showMoreButton = style([
  clippedText,
  {
    'borderRadius': 'var(--radius-pill)',
    'border': 'none',
    'background': 'transparent',
    'color': 'var(--sidebar-meta)',
    'fontSize': 'var(--text-8)',
    'padding': 'var(--space-1)',
    'minHeight': '26px',
    'cursor': 'pointer',
    ':hover': { backgroundColor: 'var(--sidebar-hover)' },
    '@media': {
      '(pointer: coarse)': { minHeight: '36px' },
    },
  },
])

export const bell = style({
  'paddingInline': 'var(--space-1)',
  'minWidth': '24px',
  'height': '24px',
  'gap': 'var(--space-1)',
  'fontSize': 'var(--text-8)',
  '@media': {
    '(pointer: coarse)': { minWidth: '32px', height: '32px' },
  },
})
globalStyle(`${bell} svg`, { color: 'var(--warning-text)' })
