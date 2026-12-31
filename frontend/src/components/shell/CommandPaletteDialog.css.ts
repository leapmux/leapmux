import { globalStyle, style } from '@vanilla-extract/css'
import { controlReset } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

export const palette = style({
  'width': '640px',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: { width: 'auto' },
  },
})

// The search field is the header, and the dialog keeps its name for a screen reader.
globalStyle(`${palette} > header`, { display: 'none' })
globalStyle(`${palette} > header + div`, {
  display: 'flex',
  flexDirection: 'column',
  padding: 0,
})
globalStyle(`${palette} [role="menu"]`, { maxHeight: 'min(60vh, 480px)' })

export const searchIcon = style({
  flexShrink: 0,
  marginInlineStart: 'var(--space-1)',
  color: 'var(--muted-foreground)',
})

export const escape = style({
  flexShrink: 0,
  marginInline: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const footer = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const hint = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const preferences = style([
  controlReset,
  {
    color: 'var(--primary)',
    cursor: 'pointer',
    selectors: {
      '&:hover': { textDecoration: 'underline' },
      '&:focus-visible': { outline: '2px solid var(--ring)', outlineOffset: '2px' },
    },
  },
])

export const targetBar = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-3)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  background: 'color-mix(in srgb, var(--muted) 45%, transparent)',
})

export const targetLabel = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const targetName = style({
  color: 'var(--foreground)',
  fontWeight: 500,
})

export const targetChangeButton = style([
  controlReset,
  {
    flexShrink: 0,
    color: 'var(--primary)',
    fontSize: 'var(--text-8)',
    fontWeight: 500,
    cursor: 'pointer',
    padding: '2px var(--space-1)',
    borderRadius: 'var(--radius-small)',
    selectors: {
      '&:hover': { textDecoration: 'underline' },
      '&:focus-visible': { outline: '2px solid var(--ring)', outlineOffset: '1px' },
    },
  },
])

export const settingBack = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    gap: 'var(--space-1)',
    padding: '0 var(--space-2) 0 var(--space-1)',
    borderRadius: 'var(--radius-full)',
    background: 'var(--card)',
    border: '1px solid var(--border)',
    color: 'var(--foreground)',
    fontSize: 'var(--text-8)',
    fontWeight: 'var(--font-medium)',
    cursor: 'pointer',
    selectors: {
      '&:hover': { background: 'var(--muted)' },
      '&:focus-visible': { outline: '2px solid var(--ring)', outlineOffset: '-2px' },
    },
  },
])

export const targetPickerList = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-1)',
  padding: 'var(--space-1) var(--space-3) var(--space-2)',
  background: 'color-mix(in srgb, var(--muted) 30%, transparent)',
})

export const targetPickerOption = style([
  controlReset,
  {
    padding: '3px var(--space-2)',
    borderRadius: 'var(--radius-small)',
    fontSize: 'var(--text-8)',
    color: 'var(--foreground)',
    background: 'var(--card)',
    border: '1px solid var(--border)',
    cursor: 'pointer',
    selectors: {
      '&:hover': { background: 'var(--muted)' },
      '&:focus-visible': { outline: '2px solid var(--ring)', outlineOffset: '1px' },
    },
  },
])

export const targetPickerOptionActive = style({
  background: 'var(--primary)',
  color: 'var(--primary-foreground)',
  borderColor: 'var(--primary)',
  selectors: {
    '&:hover': { background: 'var(--primary)' },
  },
})

export const footerStack = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})

export const previewCard = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  margin: 'var(--space-1) var(--space-2) 0',
  borderRadius: 'var(--radius-medium)',
  background: 'color-mix(in srgb, var(--muted) 55%, transparent)',
  border: '1px solid var(--border)',
})

export const previewBody = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
  flex: '1 1 auto',
})

export const previewTitleRow = style({
  display: 'flex',
  alignItems: 'baseline',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const previewName = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-7)',
  fontWeight: 600,
  color: 'var(--foreground)',
})

export const previewHint = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const previewDesc = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const previewActions = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexShrink: 0,
})

export const previewKeyHint = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '4px',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const runButton = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    gap: '4px',
    padding: '4px var(--space-2)',
    borderRadius: 'var(--radius-small)',
    fontSize: 'var(--text-8)',
    fontWeight: 600,
    background: 'var(--primary)',
    color: 'var(--primary-foreground)',
    cursor: 'pointer',
    selectors: {
      '&:hover:not(:disabled)': { opacity: 0.9 },
      '&:disabled': { opacity: 0.45, cursor: 'not-allowed' },
      '&:focus-visible': { outline: '2px solid var(--ring)', outlineOffset: '2px' },
    },
  },
])
