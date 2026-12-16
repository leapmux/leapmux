import { globalStyle, style } from '@vanilla-extract/css'
import { body as dialogBody } from '~/components/common/Dialog.css'
import { chipBase, overlineProperties } from '~/styles/shared.css'
import { bodyHeight } from '~/styles/tokens'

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
        color: 'var(--danger-text)',
      },
    },
  },
])

export const chipJoinedStart = style({
  borderStartEndRadius: 0,
  borderEndEndRadius: 0,
})

export const chipIconAddon = style([
  chipBase,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'justifyContent': 'center',
    'width': '28px',
    'height': '28px',
    'padding': 0,
    'marginInlineStart': '-1px',
    'borderRadius': '0 var(--radius-medium) var(--radius-medium) 0',
    'border': '1px solid var(--border)',
    'backgroundColor': 'var(--card)',
    'color': 'var(--muted-foreground)',
    'flexShrink': 0,
    'transition': 'border-color var(--transition-fast), background-color var(--transition-fast), color var(--transition-fast)',
    ':hover': {
      borderColor: 'var(--muted-foreground)',
      color: 'var(--foreground)',
      zIndex: 1,
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
      zIndex: 1,
    },
    ':disabled': {
      opacity: 0.5,
      cursor: 'default',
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
  ...overlineProperties,
  padding: 'var(--space-1) var(--space-2) 2px',
})

// Never set bare `display: flex` on a `[popover]` panel: it beats the UA
// `[popover]:not(:popover-open) { display: none }` rule. `popoverBase` in
// `DropdownMenu` already applies `display: flex` under `&:popover-open`.
export const folderPopover = style({
  width: 'min(540px, calc(100vw - 24px))',
  height: 'min(480px, 76dvh)',
  maxHeight: `calc(${bodyHeight} - var(--space-6) * 2)`,
  overflow: 'hidden',
  padding: 0,
  flexDirection: 'column',
  gap: 0,
})

export const folderPopoverWide = style({
  width: 'min(760px, calc(100vw - 24px))',
  height: 'min(540px, 78dvh)',
})

export const folderDialog = style({})

globalStyle(`.${folderDialog} > .${dialogBody}`, {
  padding: 0,
})

export const secondaryRow = style({
  flex: '1 0 100%',
  order: 8,
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-1)',
  marginTop: 'var(--space-2)',
  minWidth: 0,
})

export const dirPill = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minHeight: '28px',
  padding: '2px var(--space-1) 2px var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  maxWidth: '100%',
  minWidth: 0,
})

export const dirPillPath = style({
  flex: '1 1 auto',
  fontFamily: 'var(--font-mono)',
  color: 'var(--foreground)',
})

export const dirPillActions = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const dirPillAction = style([
  chipBase,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'justifyContent': 'center',
    'height': '22px',
    'padding': '0 6px',
    'border': '1px solid var(--border)',
    'backgroundColor': 'var(--background)',
    'color': 'var(--foreground)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 'var(--font-medium)',
    'borderRadius': 'var(--radius-small)',
    'transition': 'border-color var(--transition-fast), background-color var(--transition-fast), color var(--transition-fast)',
    ':hover': {
      borderColor: 'var(--muted-foreground)',
      backgroundColor: 'var(--secondary)',
      color: 'var(--foreground)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
  },
])

export const dirPillRemove = style([
  dirPillAction,
  {
    'color': 'var(--danger-text)',
    ':hover': {
      borderColor: 'color-mix(in oklab, var(--danger) 45%, var(--border))',
      backgroundColor: 'color-mix(in oklab, var(--danger) 10%, var(--card))',
      color: 'var(--danger-text)',
    },
  },
])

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
  marginTop: 'var(--space-2)',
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

/** Expanded Options card rendered below the primary launcher input. */
export const optionsPanel = style({
  width: '100%',
  minWidth: 0,
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-3)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  selectors: {
    '&[hidden]': {
      display: 'none',
    },
  },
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
