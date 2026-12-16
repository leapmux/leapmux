import { style } from '@vanilla-extract/css'
import { chipBase, clippedText, fullWidthFieldTrigger } from '~/styles/shared.css'

export const menu = style({
  minWidth: '220px',
  maxWidth: 'min(360px, calc(100vw - 24px))',
})

export const list = style({
  maxHeight: '300px',
})

/** Full-width form field trigger inheriting Warm Precision border and focus halo. */
export const fieldTrigger = style([
  fullWidthFieldTrigger,
  {
    marginBlockStart: 'var(--space-1)',
    selectors: {
      '&:disabled': {
        cursor: 'default',
        opacity: 0.6,
      },
    },
  },
])

export const fieldTriggerLabel = style({
  flexGrow: 1,
})

/** Bordered context/toolbar chip trigger (Draft Tab context bar, filter toolbars). */
export const chipTrigger = style([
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
    'fontFamily': 'var(--font-sans)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 'var(--font-medium)',
    'lineHeight': 1.35,
    'cursor': 'pointer',
    'transition': 'border-color var(--transition-fast), background-color var(--transition-fast)',
    ':hover': {
      borderColor: 'var(--muted-foreground)',
      backgroundColor: 'var(--card)',
      color: 'var(--foreground)',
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

/** Borderless ghost trigger for composer bars (bar = 28px Draft Tab, compact = slim status bar). */
export const ghostTrigger = style([
  chipBase,
  {
    display: 'inline-flex',
    alignItems: 'center',
    gap: 'var(--space-1)',
    height: '28px',
    padding: '2px var(--space-1)',
    borderRadius: 'var(--radius-medium)',
    color: 'var(--foreground)',
    fontFamily: 'var(--font-sans)',
    fontSize: 'var(--text-8)',
    fontWeight: 'var(--font-medium)',
    lineHeight: 1,
    whiteSpace: 'nowrap',
    userSelect: 'none',
    transition: 'background-color var(--transition-fast), color var(--transition-fast)',
    selectors: {
      '&:hover:not(:disabled)': {
        backgroundColor: 'var(--muted)',
        color: 'var(--foreground)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '1px',
      },
      '&:disabled': {
        opacity: 0.6,
        cursor: 'default',
      },
      '&[data-size="compact"]': {
        height: 'auto',
        color: 'var(--muted-foreground)',
        fontWeight: 'var(--font-normal)',
      },
    },
  },
])

export const triggerIcon = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const triggerLabel = style([
  clippedText,
  {
    minWidth: 0,
  },
])

export const triggerChevron = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
  opacity: 0.8,
})
