import { style } from '@vanilla-extract/css'
import { previewDialogBody } from '~/components/artifacts/artifactsLibrary.css'

export const previewNotice = style({
  padding: 'var(--space-1) var(--space-3)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--muted)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  flexShrink: 0,
})

export const previewBody = previewDialogBody

export const previewPane = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: 0,
  minWidth: 0,
  overflow: 'hidden',
})
