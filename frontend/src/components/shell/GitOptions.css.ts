import { style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'

export const inline = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const chipBranch = style({
  selectors: {
    '&[data-detached="true"]': {
      color: 'var(--warning-text)',
    },
  },
})

export const modeTriggerLabel = clippedText

export const subContentInline = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const branchFieldsGrid = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(auto-fit, minmax(200px, 1fr))',
  gap: 'var(--space-2)',
  alignItems: 'start',
  minWidth: 0,
})

/** One field in the width that it has beside another one. */
export const branchFieldAlone = style([branchFieldsGrid, {
  gridTemplateColumns: 'repeat(auto-fill, minmax(200px, 1fr))',
}])

/** The line below the field for a branch prefix. */
export const branchExample = style({
  marginBlockStart: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
})

export const loaderInline = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  margin: 0,
})

export const errorCard = style({
  backgroundColor: 'color-mix(in oklab, var(--danger) 8%, var(--card))',
  border: '1px solid color-mix(in oklab, var(--danger) 30%, var(--border))',
  borderRadius: 'var(--radius-large)',
  padding: 'var(--space-2) var(--space-3)',
  fontSize: 'var(--text-8)',
  color: 'var(--danger-text)',
  margin: 0,
})

export const errorInline = style({
  fontSize: 'var(--text-8)',
  color: 'var(--danger-text)',
  margin: 0,
})
