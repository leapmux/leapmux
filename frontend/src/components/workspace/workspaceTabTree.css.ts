import { globalStyle, style } from '@vanilla-extract/css'
import { base as iconButton, sizeSm } from '~/components/common/IconButton.css'
import { clippedText } from '~/styles/shared.css'
import { closingTabSelectors, closingTabTransition, sidebarActionRight } from '~/styles/tokens'
import { primaryAction } from '../tree/sidebarActions.css'
import { CONTENT_START_VAR, contentStart, GROUP_LEVEL_VAR, ROW_LEVEL } from './workspaceIndent'

export const treeWrapper = style({
  paddingBottom: 'var(--space-2)',
  // Exclude the entire windowed tree (place headers, `childrenWrapper`, and
  // gap spacers) from CSS scroll anchoring in any scroll container.
  overflowAnchor: 'none',
})

/** A row below a workspace. */
const levelRow = {
  vars: { [CONTENT_START_VAR]: contentStart(ROW_LEVEL) },
  paddingLeft: `var(${CONTENT_START_VAR})`,
}

export const leafNode = style({
  'containerType': 'inline-size',
  'transition': closingTabTransition,
  ...levelRow,
  ':focus-visible': {
    outline: '2px solid var(--sidebar-focus)',
    outlineOffset: '-2px',
  },
  'selectors': {
    ...closingTabSelectors,
  },
})

export const checkoutLabel = style({
  display: 'flex',
  whiteSpace: 'pre',
  minWidth: 0,
})

// Give the repository up to four characters first, then let it grow into
// the space left by the branch and qualifier. A short name uses only its
// own width, even when the label sizes itself to its content.
export const repository = style([
  clippedText,
  { flex: '1 0 min(4ch, 25%)', maxWidth: 'max-content' },
])
export const branch = style([
  clippedText,
  { whiteSpace: 'pre', flexShrink: 1 },
])
export const qualifier = style([
  clippedText,
  { whiteSpace: 'pre', flexShrink: 1 },
])

export const leafDragging = style({
  opacity: 0.4,
})

export const nativeSubagentRow = style({
  fontStyle: 'italic',
})

export const groupIcon = style({
  flexShrink: 0,
  color: 'var(--sidebar-icon)',
})

export const groupIconMuted = style({
  flexShrink: 0,
  color: 'var(--sidebar-meta)',
})

export const groupIconWarning = style({
  flexShrink: 0,
  color: 'var(--warning-text)',
})

export const pendingInlineAction = style({
  flexShrink: 0,
  marginLeft: 'auto',
  padding: '0 var(--space-2)',
  height: '18px',
  fontSize: 'var(--text-8)',
  lineHeight: 1,
})

export const tabIcon = style({
  flexShrink: 0,
})

export const tabLabel = style([
  clippedText,
  {
    // Natural content width (capped by row via flex-shrink) — not flex: 1 —
    // so getBoundingClientRect on this span reflects where the text actually
    // is. The tooltip centers over the rect; flex: 1 would stretch this into
    // the trailing empty space and place the tooltip far to the right.
    flex: '0 1 auto',
  },
])

export const childContextButton = style([iconButton, sizeSm, {
  color: 'var(--sidebar-meta)',
}])

globalStyle(`${leafNode}[data-active="true"] ${tabLabel}`, {
  fontWeight: 'var(--font-medium)',
})

export const placeRow = style({
  ...levelRow,
  selectors: {
    '&[data-detach-drop="true"]': {
      outline: '1px dashed var(--primary)',
      outlineOffset: '-1px',
      backgroundColor: 'var(--accent)',
    },
  },
})

// Hide only Close on touch screens. The same tray contains the long-press
// menu, and the shared menuTrigger rule already hides its three-dot button.
globalStyle(`${leafNode} ${primaryAction}`, {
  '@media': {
    '(pointer: coarse)': {
      display: 'none',
    },
  },
})

export const tabRenameInput = style({
  'flex': 1,
  'fontSize': 'var(--text-7)',
  'fontWeight': 'var(--font-normal)',
  'color': 'var(--foreground)',
  'backgroundColor': 'var(--background)',
  'border': '1px solid var(--ring)',
  'borderRadius': 'var(--radius-small)',
  'padding': '0 var(--space-1)',
  'outline': 'none',
  'minWidth': 0,
  ':focus-visible': {
    boxShadow: '0 0 0 2px var(--ring)',
  },
})

/**
 * The button around an arrow. It ends where the content starts, so its size moves neither the arrow nor the content, and
 * a finger that means the title never hits it.
 */
function disclosureBox(sizePx: number) {
  return {
    left: `calc(var(${CONTENT_START_VAR}) - ${sizePx}px)`,
    width: `${sizePx}px`,
    height: `${sizePx}px`,
  }
}

export const childDisclosure = style({
  'position': 'absolute',
  'insetBlock': 0,
  'marginBlock': 'auto',
  'padding': '0 var(--space-1) 0 0',
  ...disclosureBox(24),
  'minHeight': 0,
  'border': 0,
  'background': 'transparent',
  'color': 'var(--sidebar-meta)',
  'display': 'inline-flex',
  'alignItems': 'center',
  'justifyContent': 'flex-end',
  ':focus-visible': {
    outline: '2px solid var(--sidebar-focus)',
    outlineOffset: '-2px',
  },
  '@media': {
    '(pointer: coarse)': disclosureBox(32),
  },
})

globalStyle(`[data-contains-current="true"] > ${childDisclosure}`, {
  backgroundColor: 'var(--sidebar-selected)',
  borderRadius: 'var(--radius-medium)',
})

globalStyle(`[data-contains-current="true"] > ${childDisclosure} svg`, {
  color: 'var(--sidebar-icon)',
  strokeWidth: 3,
})

export const parentDropHint = style({
  color: 'var(--primary)',
  fontSize: 'var(--text-8)',
})

export const pin = style({ display: 'inline-flex', flexShrink: 0, color: 'var(--sidebar-meta)' })

export const sidebarGrip = style({
  selectors: {
    '&&': {
      width: '36px',
      height: '36px',
      position: 'absolute',
      right: sidebarActionRight,
      top: 'calc(50% - 18px)',
    },
  },
})

globalStyle(`${leafNode}[data-parent-drop], ${placeRow}[data-detach-drop]`, {
  backgroundColor: 'var(--sidebar-selected)',
})

export const dropCueContainer = style({ position: 'relative' })
export const gapDropCue = style({})
globalStyle(`:is(${leafNode}, ${placeRow})[data-insert]::after`, { content: '""' })
globalStyle(`:is(${leafNode}, ${placeRow})[data-insert]::after, ${gapDropCue}`, {
  position: 'absolute',
  pointerEvents: 'none',
  left: contentStart(`(var(--drop-depth) + var(${GROUP_LEVEL_VAR}, 0))`),
  right: 'var(--space-1)',
  height: '1px',
  background: 'var(--primary)',
  borderRadius: 'var(--radius-full)',
})
globalStyle(`:is(${leafNode}, ${placeRow})[data-insert="before"]::after`, { top: 0 })
globalStyle(`:is(${leafNode}, ${placeRow})[data-insert="after"]::after`, { bottom: 0 })
