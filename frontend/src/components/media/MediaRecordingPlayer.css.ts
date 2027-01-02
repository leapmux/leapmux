import { style } from '@vanilla-extract/css'

export const player = style({
  position: 'absolute',
  inset: 0,
  zIndex: 3,
  display: 'flex',
  flexDirection: 'column',
  backgroundColor: 'var(--muted)',
})

export const playerBar = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  minWidth: 0,
  flexWrap: 'wrap',
})

export const scrubberWrap = style({
  position: 'relative',
  flex: 1,
  minWidth: '80px',
  display: 'flex',
  alignItems: 'center',
})

export const playerScrubber = style({
  width: '100%',
  margin: 0,
})

export const markerTrack = style({
  position: 'absolute',
  insetInline: '6px',
  top: '100%',
  height: '6px',
  pointerEvents: 'none',
})

export const markerDot = style({
  position: 'absolute',
  top: '1px',
  width: '4px',
  height: '4px',
  borderRadius: 'var(--radius-full)',
  transform: 'translateX(-50%)',
  backgroundColor: 'var(--primary)',
  pointerEvents: 'auto',
  cursor: 'pointer',
  border: 'none',
  padding: 0,
})

export const markerDotError = style({
  backgroundColor: 'var(--danger-text)',
})

export const playerTime = style({
  flexShrink: 0,
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--muted-foreground)',
  whiteSpace: 'nowrap',
})

export const barActions = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const labeledButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const fallbackBanner = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-3)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  color: 'var(--warning-text)',
  fontSize: 'var(--text-8)',
})

export const playerError = style({
  margin: 0,
  padding: 'var(--space-1) var(--space-3)',
  overflowWrap: 'anywhere',
})

export const playerBody = style({
  display: 'flex',
  flex: 1,
  minHeight: 0,
  minWidth: 0,
})

export const playerStage = style({
  position: 'relative',
  flex: 1,
  minHeight: 0,
  minWidth: 0,
  overflow: 'hidden',
})

export const mediaCanvas = style({
  position: 'absolute',
  inset: 0,
  width: '100%',
  height: '100%',
  display: 'block',
})

export const mediaVideo = style({
  position: 'absolute',
  inset: 0,
  width: '100%',
  height: '100%',
  objectFit: 'contain',
  display: 'block',
})

/** Keeps a mark visible on each color of a picture, which does not follow the theme. */
export const pictureMarkOutline = '0 0 0 1px white, inset 0 0 0 1px white'

/** The area that an action changed. */
export const changeBox = style({
  position: 'absolute',
  boxSizing: 'border-box',
  borderRadius: 'var(--radius-small)',
  border: '2px solid var(--primary)',
  boxShadow: pictureMarkOutline,
  backgroundColor: 'color-mix(in srgb, var(--primary) 14%, transparent)',
  pointerEvents: 'none',
})

/** The point that an action used. */
export const clickMark = style({
  position: 'absolute',
  boxSizing: 'border-box',
  width: '24px',
  height: '24px',
  borderRadius: 'var(--radius-full)',
  border: '2px solid var(--primary)',
  boxShadow: pictureMarkOutline,
  transform: 'translate(-50%, -50%)',
  pointerEvents: 'none',
})

export const timelineSidebar = style({
  width: '240px',
  flexShrink: 0,
  borderLeft: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  display: 'flex',
  flexDirection: 'column',
  minHeight: 0,
})

export const timelineHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  padding: 'var(--space-2) var(--space-3)',
  borderBottom: '1px solid var(--border)',
  fontSize: 'var(--text-8)',
  fontWeight: 600,
  color: 'var(--foreground)',
})

export const timelineList = style({
  flex: 1,
  minHeight: 0,
  overflowY: 'auto',
  margin: 0,
  padding: 'var(--space-1)',
  listStyle: 'none',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})

export const timelineItem = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'flex-start',
  gap: '2px',
  width: '100%',
  textAlign: 'left',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid transparent',
  backgroundColor: 'transparent',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--muted)',
      borderColor: 'var(--border)',
    },
  },
})

export const timelineItemTime = style({
  fontFamily: 'var(--font-mono)',
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

export const timelineItemLabel = style({
  fontWeight: 500,
  overflowWrap: 'anywhere',
})

export const timelineItemDetail = style({
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
})
