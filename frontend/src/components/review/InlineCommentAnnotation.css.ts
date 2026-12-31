import { keyframes, style } from '@vanilla-extract/css'
import { HOVER_VEIL_EXPR } from '~/generated/contracts/design-tokens'
import { controlReset } from '~/styles/shared.css'

/**
 * Restore the app UI theme tokens that `codeSurfaceTheme` repoints to
 * `--code-*` on `.diffContainer` and `.codeViewContainer`. Without this reset,
 * inline comment cards inherit `--code-card` (a 15% foreground tint meant for
 * small code-block chips) and mix syntax-theme polarity with app UI tokens.
 */
const appUiSurfaceReset = {
  colorScheme: 'var(--ui-color-scheme)',
  vars: {
    '--background': 'var(--ui-background)',
    '--foreground': 'var(--ui-foreground)',
    '--hover-veil': HOVER_VEIL_EXPR,
    '--card': 'var(--ui-card)',
    '--border': 'var(--ui-border)',
    '--muted-foreground': 'var(--ui-muted-foreground)',
    '--faint-foreground': 'var(--ui-faint-foreground)',
    '--accent': 'var(--ui-accent)',
    '--danger': 'var(--ui-danger)',
    '--success': 'var(--ui-success)',
  },
} as const

const pulseAnim = keyframes({
  '0%': {
    boxShadow: '0 0 0 0 var(--primary-subtle)',
  },
  '40%': {
    boxShadow: '0 0 0 3px var(--primary-subtle)',
  },
  '100%': {
    boxShadow: '0 0 0 0 transparent',
  },
})

export const slotGroup = style({
  ...appUiSurfaceReset,
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-7)',
  lineHeight: 1.45,
  color: 'var(--foreground)',
  whiteSpace: 'normal',
  userSelect: 'text',
  cursor: 'default',
})

export const commentCard = style({
  ...appUiSurfaceReset,
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  minWidth: 0,
})

export const commentCardHighlighted = style({
  borderColor: 'var(--primary)',
  animation: `${pulseAnim} 1.4s ease-out 1`,
})

export const cardHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const headerMeta = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  flex: '1 1 auto',
})

export const rangeBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '4px',
  padding: '1px var(--space-2)',
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--primary-subtle)',
  color: 'var(--primary)',
  fontSize: 'var(--text-8)',
  fontWeight: 500,
  whiteSpace: 'nowrap',
  flexShrink: 0,
})

export const collapsedPreview = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  minWidth: 0,
  flex: '1 1 auto',
})

export const cardActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: '2px',
  flexShrink: 0,
})

export const cardBody = style({
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  minWidth: 0,
  overflowWrap: 'anywhere',
})

export const attachmentRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-1)',
  alignItems: 'center',
})

export const attachmentChip = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'gap': 'var(--space-1)',
    'padding': '2px var(--space-2)',
    'borderRadius': 'var(--radius-small)',
    'border': '1px solid var(--border)',
    'backgroundColor': 'var(--faint)',
    'color': 'var(--foreground)',
    'fontSize': 'var(--text-8)',
    'cursor': 'pointer',
    'maxWidth': '240px',
    ':hover': {
      backgroundColor: 'var(--accent)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
  },
])

export const attachmentChipName = style({
  minWidth: 0,
})

export const attachmentChipSize = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const previewImageBox = style({
  marginTop: 'var(--space-1)',
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--faint)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  alignItems: 'flex-start',
})

export const previewImage = style({
  maxWidth: '100%',
  maxHeight: '240px',
  borderRadius: 'var(--radius-small)',
  objectFit: 'contain',
})

export const editorError = style({
  margin: 0,
  color: 'var(--danger-text)',
  fontSize: 'var(--text-8)',
})
