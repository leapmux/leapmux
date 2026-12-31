import { style } from '@vanilla-extract/css'
import { codeSurface } from '~/components/chat/syntaxTokenColors.css'

export const experienceRoot = style({
  display: 'flex',
  flexDirection: 'column',
  height: '100%',
  minHeight: 0,
  minWidth: 0,
  backgroundColor: 'var(--card)',
  color: 'var(--foreground)',
})

export const experienceDialogRoot = style({
  height: 'min(78vh, 680px)',
  maxHeight: 'calc(100dvh - 80px)',
})

export const topControls = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-3)',
  backgroundColor: 'var(--card)',
  flexShrink: 0,
})

export const searchRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const searchInputShell = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flex: '1 1 260px',
  minWidth: 0,
  height: '36px',
  padding: '0 var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
  selectors: {
    '&:focus-within': {
      borderColor: 'var(--primary)',
      boxShadow: '0 0 0 2px color-mix(in oklab, var(--primary) 18%, transparent)',
    },
  },
})

export const searchInput = style({
  flex: '1 1 auto',
  minWidth: '80px',
  height: '100%',
  border: 'none',
  backgroundColor: 'transparent',
  color: 'var(--foreground)',
  fontSize: 'var(--text-6)',
  outline: 'none',
  selectors: {
    '&::placeholder': {
      color: 'var(--muted-foreground)',
    },
  },
})

export const flagToggleGroup = style({
  display: 'flex',
  alignItems: 'center',
  gap: '2px',
  flexShrink: 0,
})

export const flagToggle = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  height: '24px',
  minWidth: '26px',
  padding: '0 6px',
  borderRadius: 'var(--radius-small)',
  border: '1px solid transparent',
  backgroundColor: 'transparent',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  fontFamily: 'var(--font-mono)',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--accent)',
      color: 'var(--foreground)',
    },
  },
})

export const flagToggleActive = style({
  backgroundColor: 'color-mix(in oklab, var(--primary) 16%, transparent)',
  borderColor: 'color-mix(in oklab, var(--primary) 42%, transparent)',
  color: 'var(--primary)',
})

export const filterBarRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const domainTabsWrap = style({
  overflowX: 'auto',
  minWidth: 0,
  padding: '0 var(--space-3) var(--space-2)',
  flexShrink: 0,
})

export const horizontalDivider = style({
  height: '1px',
  width: '100%',
  backgroundColor: 'var(--border)',
  flexShrink: 0,
})

export const bodySplit = style({
  display: 'grid',
  gridTemplateColumns: 'minmax(260px, 42%) 1px minmax(0, 1fr)',
  flex: '1 1 auto',
  minHeight: 0,
  minWidth: 0,
})

export const bodySingleColumn = style({
  display: 'flex',
  flexDirection: 'column',
  flex: '1 1 auto',
  minHeight: 0,
  minWidth: 0,
})

export const verticalDivider = style({
  width: '1px',
  height: '100%',
  backgroundColor: 'var(--border)',
})

export const resultsList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  padding: 'var(--space-2)',
  overflowY: 'auto',
  minHeight: 0,
  minWidth: 0,
})

export const sectionHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  padding: 'var(--space-2) var(--space-2) var(--space-1)',
  fontSize: 'var(--text-8)',
  fontWeight: 600,
  color: 'var(--muted-foreground)',
  textTransform: 'uppercase',
  letterSpacing: '0.04em',
})

export const sectionShowAll = style({
  border: 'none',
  backgroundColor: 'transparent',
  color: 'var(--primary)',
  fontSize: 'var(--text-8)',
  fontWeight: 500,
  textTransform: 'none',
  letterSpacing: 'normal',
  cursor: 'pointer',
  padding: '0 var(--space-1)',
})

export const resultRow = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '4px',
  width: '100%',
  textAlign: 'left',
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid transparent',
  backgroundColor: 'transparent',
  color: 'var(--foreground)',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--accent)',
    },
  },
})

export const resultRowSelected = style({
  backgroundColor: 'color-mix(in oklab, var(--primary) 10%, var(--card))',
  borderColor: 'color-mix(in oklab, var(--primary) 34%, transparent)',
})

export const resultHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const resultTitleGroup = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
  fontWeight: 600,
  fontSize: 'var(--text-7)',
})

export const resultBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  padding: '1px 6px',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--secondary)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  whiteSpace: 'nowrap',
  flexShrink: 0,
})

export const resultMeta = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const resultSnippet = style({
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  lineHeight: 1.45,
  overflow: 'hidden',
  display: '-webkit-box',
  WebkitLineClamp: 2,
  WebkitBoxOrient: 'vertical',
  wordBreak: 'break-word',
})

export const matchMark = style({
  backgroundColor: 'color-mix(in oklab, var(--warning) 28%, transparent)',
  color: 'inherit',
  borderRadius: '3px',
  padding: '0 2px',
})

export const matchMarkActive = style({
  backgroundColor: 'color-mix(in oklab, var(--primary) 26%, transparent)',
  boxShadow: 'inset 0 0 0 1px color-mix(in oklab, var(--primary) 50%, transparent)',
})

export const previewPane = style({
  display: 'flex',
  flexDirection: 'column',
  minHeight: 0,
  minWidth: 0,
  overflow: 'hidden',
  backgroundColor: 'var(--background)',
})

export const previewHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-3)',
  flexWrap: 'wrap',
})

export const previewHeaderTitle = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
  flex: '1 1 auto',
})

export const previewTitleText = style({
  fontSize: 'var(--text-6)',
  fontWeight: 600,
  color: 'var(--foreground)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const previewSubtitleText = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const previewActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const previewBody = style({
  flex: '1 1 auto',
  overflowY: 'auto',
  padding: 'var(--space-3)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const previewCard = style({
  padding: 'var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  fontSize: 'var(--text-7)',
  lineHeight: 1.5,
  whiteSpace: 'pre-wrap',
  wordBreak: 'break-word',
})

export const codePreviewPre = style({
  margin: 0,
  padding: 'var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.55,
  overflowX: 'auto',
  whiteSpace: 'pre',
})

// Paint the code preview surface and dual-theme syntax token spans through the
// shared codeSurface helper so light/dark syntax variants stay paired.
codeSurface(codePreviewPre, 'page', [
  { suffix: ' span[data-syntax-token]', bg: true },
])

export const emptyState = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-6)',
  textAlign: 'center',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-7)',
  flex: '1 1 auto',
})

export const footerBar = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  backgroundColor: 'var(--card)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  flexShrink: 0,
  flexWrap: 'wrap',
})

export const warningPill = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: '2px 8px',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'color-mix(in oklab, var(--warning) 18%, transparent)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
})

export const errorBanner = style({
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'color-mix(in oklab, var(--danger) 14%, transparent)',
  color: 'var(--danger)',
  fontSize: 'var(--text-8)',
  margin: '0 var(--space-3)',
})

export const keyHintRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})
