import { style } from '@vanilla-extract/css'
import { dialogAlertPadding, dialogAlertTextProperties } from '~/styles/shared.css'

/**
 * Unified warning callout frame holding both the `role="alert"` copy and the
 * optional force-delete acknowledgement checkbox separated by a hairline.
 * Keeping the checkbox outside `role="alert"` avoids re-announcing the live
 * alert region when the user toggles the checkbox.
 */
export const container = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  width: '100%',
  minWidth: 0,
  padding: dialogAlertPadding,
  backgroundColor: 'var(--lm-warning-subtle)',
  border: '1px solid var(--border)',
  borderInlineStartWidth: '3px',
  borderInlineStartColor: 'var(--warning)',
  borderRadius: 'var(--radius-medium)',
})

export const callout = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  width: '100%',
  margin: 0,
  padding: 0,
  border: 'none',
  borderRadius: 0,
  backgroundColor: 'transparent',
  ...dialogAlertTextProperties,
})

export const heading = style({
  margin: 0,
  fontWeight: 'var(--font-semibold)',
})

export const checkboxRow = style({
  display: 'grid',
  gridTemplateColumns: 'auto 1fr',
  alignItems: 'center',
  gap: 'var(--space-2)',
  margin: 0,
  paddingTop: 'var(--space-2)',
  borderTop: '1px solid color-mix(in oklab, var(--warning) 28%, var(--border))',
  color: 'var(--foreground)',
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-medium)',
  lineHeight: 'var(--leading-normal)',
  cursor: 'pointer',
  selectors: {
    '&:has(input:disabled)': {
      cursor: 'not-allowed',
      opacity: 0.65,
    },
  },
})

export const checkboxInput = style({
  margin: 0,
  flexShrink: 0,
})
