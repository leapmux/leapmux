import { style } from '@vanilla-extract/css'
import { overlineProperties } from '~/styles/shared.css'

export const container = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

export const switchRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
  flexWrap: 'wrap',
})

export const switchLabel = style({
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
})

export const sectionGroup = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  paddingTop: 'var(--space-1)',
})

export const fieldBlock = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const fieldLabel = style({
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
})

export const fieldHelp = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const summaryRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
  flexWrap: 'wrap',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
})

export const summaryText = style({
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
})

export const diagnosticsCard = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
})

export const diagnosticsHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
})

export const diagnosticsTitle = style(overlineProperties)

export const diagnosticsList = style({
  margin: 0,
  paddingLeft: 'var(--space-4)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const diagnosticKey = style({
  color: 'var(--foreground)',
  fontWeight: 'var(--font-medium)',
})

export const diagnosticCode = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  wordBreak: 'break-all',
})

export const alertRow = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
})

export const buttonContent = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})
