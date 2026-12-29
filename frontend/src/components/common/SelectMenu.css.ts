import { style } from '@vanilla-extract/css'
import { chipBase, fullWidthFieldTrigger } from '~/styles/shared.css'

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
      '&[aria-invalid="true"], &[aria-invalid="true"]:hover:not(:disabled)': {
        borderColor: 'var(--danger)',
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
      '&[data-customized="true"]': {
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

export const triggerIcon = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const triggerChevron = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
  opacity: 0.75,
})
