import { globalStyle, keyframes, style } from '@vanilla-extract/css'
import { pictureMarkOutline } from '~/components/media/MediaRecordingPlayer.css'
import { overlineProperties } from '~/styles/shared.css'

const rippleExpand = keyframes({
  '0%': { transform: 'translate(-50%, -50%) scale(0.3)', opacity: 0.9 },
  '100%': { transform: 'translate(-50%, -50%) scale(2.1)', opacity: 0 },
})

export const pane = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: 0,
  minWidth: 0,
})

// --- Toolbar ---

export const toolbar = style({
  containerType: 'inline-size',
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  borderBottom: '1px solid var(--border)',
  minWidth: 0,
})

export const toolbarGroup = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
})

/**
 * The free space between both groups, with the badge in it. Its width does not follow the
 * text of the badge, whose numbers change all the time. Otherwise the toolbar would begin
 * and end a second row, and the desktop would jump under the pointer.
 */
export const toolbarStatus = style({
  'display': 'flex',
  'flex': '1 1 6rem',
  'minWidth': 0,
  '@container': {
    // On a phone, both groups take a row each. The badge would need a third one.
    '(width < 480px)': { display: 'none' },
  },
})

export const telemetryBadge = style({
  minWidth: 0,
  fontFamily: 'var(--font-mono)',
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
})

export const recordingActive = style({
  color: 'var(--danger-text)',
})

globalStyle(`${recordingActive} svg`, {
  fill: 'currentColor',
})

export const minimapWrap = style({
  padding: 'var(--space-2)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: '220px',
})

export const minimapTitle = style({
  ...overlineProperties,
  margin: 0,
})

export const minimapSvg = style({
  width: '100%',
  height: '110px',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--muted)',
})

// --- Control banner ---

export const banner = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  margin: 'var(--space-2) var(--space-2) 0',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-7)',
})

export const bannerBlocked = style({
  borderColor: 'var(--warning)',
  backgroundColor: 'var(--card)',
})

export const bannerPrivate = style({
  borderColor: 'var(--primary)',
  backgroundColor: 'var(--card)',
})

export const bannerRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const bannerText = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  overflowWrap: 'anywhere',
})

export const bannerActions = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexShrink: 0,
  flexWrap: 'wrap',
})

export const agentDot = style({
  width: '8px',
  height: '8px',
  flexShrink: 0,
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--primary)',
})

export const localDot = style({
  width: '8px',
  height: '8px',
  flexShrink: 0,
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--warning)',
})

export const nobodyDot = style({
  width: '8px',
  height: '8px',
  flexShrink: 0,
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--muted-foreground)',
})

export const blockedDetail = style({
  margin: 0,
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  overflowWrap: 'anywhere',
})

export const handoffLine = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  minWidth: 0,
  fontWeight: 600,
  overflowWrap: 'anywhere',
})

export const labeledButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

// --- Content & Viewport ---

export const content = style({
  position: 'relative',
  flex: 1,
  minHeight: 0,
  backgroundColor: 'var(--muted)',
  overflow: 'hidden',
})

globalStyle(`${banner} + ${content}`, {
  marginTop: 'var(--space-2)',
})

/** Scrolls a picture of real size. */
export const viewportScroller = style({
  position: 'absolute',
  inset: 0,
  overflow: 'hidden',
  overscrollBehavior: 'contain',
})

/** The user sees a picture to scroll. Otherwise, the scrollbars are hidden, and the scroll position stays. */
export const viewportScrollerActive = style({
  overflow: 'auto',
})

/** An invisible box as large as a picture of real size. It gives the scrollbars their range. */
export const scrollRange = style({
  position: 'absolute',
  top: 0,
  left: 0,
  pointerEvents: 'none',
})

/**
 * The visible part of the scroll element, without the scrollbars. It is a direct child
 * of that element, because a percentage counts from the parent, and the units of a
 * container query include the scrollbars.
 */
export const viewport = style({
  position: 'sticky',
  top: 0,
  left: 0,
  width: '100%',
  height: '100%',
  overflow: 'hidden',
  touchAction: 'none',
  outline: 'none',
})

/** A finger scrolls the picture while it does not act on the desktop. */
export const viewportScrollsByTouch = style({
  touchAction: 'pan-x pan-y',
})

export const canvas = style({
  position: 'absolute',
  inset: 0,
  width: '100%',
  height: '100%',
  // Oat limits an image and a canvas to the width of its parent. A picture of real size is wider.
  maxWidth: 'none',
})

export const overlaySvg = style({
  position: 'absolute',
  inset: 0,
  width: '100%',
  height: '100%',
  pointerEvents: 'none',
  zIndex: 1,
})

/** The box around the element under the pointer. */
export const pickHoverBox = style({
  fill: 'color-mix(in srgb, var(--primary) 14%, transparent)',
  stroke: 'var(--primary)',
  strokeWidth: 2,
})

/** The box that the user drags around a region. */
export const pickDragBox = style({
  fill: 'color-mix(in srgb, var(--primary) 18%, transparent)',
  stroke: 'var(--primary)',
  strokeDasharray: '5 3',
  strokeWidth: 2,
})

export const keyboardSink = style({
  position: 'absolute',
  left: 0,
  top: 0,
  width: '1px',
  height: '1px',
  padding: 0,
  border: 0,
  opacity: 0,
  resize: 'none',
  overflow: 'hidden',
  pointerEvents: 'none',
})

export const remoteCursor = style({
  position: 'absolute',
  pointerEvents: 'none',
  zIndex: 2,
  display: 'inline-flex',
  alignItems: 'flex-start',
  gap: 'var(--space-1)',
})

/** The arrow for a pointer without an image. Its tip is 2px inside the icon. */
export const cursorArrow = style({
  display: 'inline-flex',
  transform: 'translate(-2px, -2px)',
})

// The arrow lies on the picture of the desktop, which does not follow the theme of LeapMux.
globalStyle(`${cursorArrow} svg`, {
  fill: 'black',
  stroke: 'white',
})

/** The image of the pointer of the desktop. The viewport gives its size and moves its hotspot to the point. */
export const cursorShape = style({
  flexShrink: 0,
})

export const ghostCursorLabel = style({
  padding: '1px var(--space-1)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--primary)',
  color: 'var(--primary-foreground)',
  fontSize: 'var(--text-8)',
  fontWeight: 600,
  whiteSpace: 'nowrap',
  boxShadow: 'var(--shadow-small)',
})

export const clickRipple = style({
  position: 'absolute',
  width: '24px',
  height: '24px',
  borderRadius: 'var(--radius-full)',
  border: '2px solid var(--primary)',
  boxShadow: pictureMarkOutline,
  pointerEvents: 'none',
  zIndex: 2,
  animation: `${rippleExpand} 420ms ease-out forwards`,
})

export const keycapHud = style({
  position: 'absolute',
  left: 'var(--space-3)',
  bottom: 'var(--space-3)',
  zIndex: 2,
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  boxShadow: 'var(--shadow-medium)',
  pointerEvents: 'none',
})

export const shortcutGrabPill = style({
  position: 'absolute',
  top: 'var(--space-2)',
  right: 'var(--space-2)',
  zIndex: 2,
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-pill)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
  boxShadow: 'var(--shadow-small)',
})

/** A message that covers the picture. */
export const curtain = style({
  position: 'absolute',
  inset: 0,
  zIndex: 2,
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-6)',
  backgroundColor: 'var(--muted)',
  color: 'var(--muted-foreground)',
  textAlign: 'center',
})

// --- The context lines of a pick, in its popover ---

export const pickMeta = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  fontFamily: 'var(--font-mono)',
  overflowWrap: 'anywhere',
})

// --- Status / Preflight View ---

export const statusOverlay = style({
  position: 'absolute',
  inset: 0,
  zIndex: 2,
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  // A card can be taller than the pane. Without `safe`, its top would be out of the reach of the scrollbar.
  justifyContent: 'safe center',
  gap: 'var(--space-3)',
  padding: 'var(--space-6)',
  backgroundColor: 'var(--muted)',
  color: 'var(--foreground)',
  overflowY: 'auto',
})

export const statusCard = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  width: 'min(640px, 100%)',
  padding: 'var(--space-4)',
  borderRadius: 'var(--radius-large)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  boxShadow: 'var(--shadow-small)',
  textAlign: 'start',
})

export const statusTitle = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  margin: 0,
  fontSize: 'var(--text-6)',
  fontWeight: 600,
})

export const statusMessage = style({
  margin: 0,
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-7)',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const checklist = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  margin: 0,
  padding: 0,
  listStyle: 'none',
})

export const checklistRow = style({
  display: 'flex',
  alignItems: 'flex-start',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
})

export const checkReady = style({
  flexShrink: 0,
  color: 'var(--success-text)',
})

export const checkRequired = style({
  flexShrink: 0,
  color: 'var(--warning-text)',
})

export const checklistLabel = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
})

export const checklistHeading = style({
  fontWeight: 600,
  fontSize: 'var(--text-7)',
})

export const checklistDetail = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
})

export const warningBox = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  fontSize: 'var(--text-8)',
})

export const noticeBox = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--muted)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

export const statusActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

// --- Activity Drawer ---

export const activityPanel = style({
  position: 'absolute',
  top: 0,
  right: 0,
  bottom: 0,
  zIndex: 2,
  display: 'flex',
  flexDirection: 'column',
  width: 'min(380px, 100%)',
  borderInlineStart: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  boxShadow: 'var(--shadow-medium)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
})

export const activityHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2) var(--space-1) var(--space-3)',
  borderBottom: '1px solid var(--border)',
})

export const activityHeading = style({
  ...overlineProperties,
  margin: 0,
})

export const activityLog = style({
  flex: 1,
  minHeight: 0,
  overflowY: 'auto',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
})

export const activityList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  margin: 0,
  padding: 0,
  listStyle: 'none',
})

export const activityEntry = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
  paddingBottom: 'var(--space-1)',
  borderBottom: '1px solid var(--border)',
})

export const activityLine = style({
  display: 'flex',
  alignItems: 'baseline',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const activityTime = style({
  flexShrink: 0,
  fontFamily: 'var(--font-mono)',
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--muted-foreground)',
})

export const activityEventKind = style({
  flexShrink: 0,
  marginLeft: 'auto',
  fontFamily: 'var(--font-mono)',
  color: 'var(--muted-foreground)',
})

export const activityDetail = style({
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
})

export const activityNote = style({
  margin: 0,
  color: 'var(--muted-foreground)',
})
