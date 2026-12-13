import { style } from '@vanilla-extract/css'
import { chipBase } from '~/styles/shared.css'

export const bar = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-1) var(--space-2)',
  minWidth: 0,
})

export const chipSection = style({
  display: 'contents',
})

export const chipItem = style({
  display: 'inline-flex',
  alignItems: 'center',
  minWidth: 0,
  maxWidth: '100%',
  order: 0,
})

export const chip = style([
  chipBase,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'gap': 'var(--space-1)',
    'minHeight': '28px',
    'maxWidth': '240px',
    'minWidth': 0,
    'padding': '2px var(--space-2)',
    'borderRadius': 'var(--radius-medium)',
    'border': '1px solid var(--border)',
    'backgroundColor': 'var(--card)',
    'color': 'var(--foreground)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 'var(--font-medium)',
    'lineHeight': 1.35,
    'cursor': 'pointer',
    'transition': 'border-color var(--transition-fast), background-color var(--transition-fast)',
    ':hover': {
      borderColor: 'var(--muted-foreground)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
    ':disabled': {
      opacity: 0.6,
      cursor: 'default',
    },
    'selectors': {
      '&[data-active="true"], &[data-customized="true"]': {
        borderColor: 'color-mix(in oklab, var(--primary) 45%, var(--border))',
        backgroundColor: 'color-mix(in oklab, var(--primary) 9%, var(--card))',
      },
      '&[data-error="true"]': {
        borderColor: 'color-mix(in oklab, var(--danger) 55%, var(--border))',
        backgroundColor: 'color-mix(in oklab, var(--danger) 10%, var(--card))',
        color: 'var(--danger)',
      },
    },
  },
])

export const chipIcon = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const chipLabel = style({
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  minWidth: 0,
})

export const chipMeta = style({
  color: 'var(--muted-foreground)',
  fontWeight: 'var(--font-normal)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  maxWidth: '140px',
})

export const chipChevron = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
  opacity: 0.75,
})

export const chipMenu = style({
  minWidth: '220px',
  maxWidth: 'min(360px, calc(100vw - 24px))',
  padding: 'var(--space-1)',
})

export const chipMenuHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  borderBottom: '1px solid var(--border)',
  marginBottom: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--muted-foreground)',
})

export const chipMenuList = style({
  display: 'flex',
  flexDirection: 'column',
  maxHeight: '280px',
  overflowY: 'auto',
})

export const chipMenuEmpty = style({
  padding: 'var(--space-2)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  textAlign: 'center',
})

export const chipMenuGroup = style({
  padding: 'var(--space-1) var(--space-2) 2px',
  fontSize: '10px',
  fontWeight: 'var(--font-semibold)',
  letterSpacing: '0.05em',
  textTransform: 'uppercase',
  color: 'var(--muted-foreground)',
})

// Never set bare `display: flex` on a `[popover]` panel: it beats the UA
// `[popover]:not(:popover-open) { display: none }` rule. `popoverBase` in
// `DropdownMenu` already applies `display: flex` under `&:popover-open`.
export const folderPopover = style({
  width: 'min(540px, calc(100vw - 24px))',
  maxHeight: 'min(480px, 72vh)',
  overflowY: 'auto',
  padding: 'var(--space-3)',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const secondaryRow = style({
  flex: '1 0 100%',
  order: 8,
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const subtleActionChip = style([
  chipBase,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'gap': 'var(--space-1)',
    'minHeight': '24px',
    'padding': '1px var(--space-2)',
    'borderRadius': 'var(--radius-medium)',
    'border': '1px solid transparent',
    'backgroundColor': 'transparent',
    'color': 'var(--muted-foreground)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 'var(--font-medium)',
    'cursor': 'pointer',
    ':hover': {
      color: 'var(--foreground)',
      borderColor: 'var(--border)',
      backgroundColor: 'var(--card)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
    ':disabled': {
      opacity: 0.5,
      cursor: 'default',
    },
  },
])

export const dirPill = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: '2px var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--secondary)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  maxWidth: '100%',
  minWidth: 0,
})

export const dirPillPath = style({
  fontFamily: 'var(--font-mono)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  minWidth: 0,
})

export const dirPillAction = style({
  'display': 'inline-flex',
  'alignItems': 'center',
  'justifyContent': 'center',
  'padding': '0 4px',
  'border': 'none',
  'background': 'transparent',
  'color': 'var(--muted-foreground)',
  'fontSize': 'var(--text-8)',
  'cursor': 'pointer',
  'borderRadius': 'var(--radius-small)',
  ':hover': {
    color: 'var(--foreground)',
    backgroundColor: 'var(--card)',
  },
})

export const attachedPanel = style({
  flex: '1 0 100%',
  width: '100%',
  minWidth: 0,
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-3)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  marginTop: 'var(--space-1)',
  selectors: {
    '&[hidden]': {
      display: 'none',
    },
  },
})

export const attachedFolder = style({
  order: 10,
})

export const attachedGit = style({
  order: 20,
})

export const attachedOptions = style({
  order: 30,
})

export const attachedBanner = style({
  flex: '1 0 100%',
  width: '100%',
  minWidth: 0,
})

export const inlineStatusChip = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minHeight: '28px',
  padding: '2px var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  order: 0,
})
