import { globalStyle, style } from '@vanilla-extract/css'
import { overlineProperties } from '~/styles/shared.css'

// One stylesheet for every part of a Browser tab's pane: the toolbar, the
// control banner, the viewport, the activity drawer, the
// recording player, and the status views. The parts render only inside the
// pane, and their layout is one layout.

/** The pane: the toolbar and the banner on top, the page below them. */
export const pane = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: 0,
  minWidth: 0,
})

// --- Toolbar ---

export const toolbar = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: 'var(--space-1) var(--space-2)',
  borderBottom: '1px solid var(--border)',
  minWidth: 0,
})

/** The URL field's form, which takes the room the buttons leave. */
export const urlForm = style({
  flex: 1,
  minWidth: 0,
  display: 'flex',
})

export const urlInput = style({
  flex: 1,
  minWidth: 0,
  height: '28px',
  padding: '0 var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
})

/** Record while a recording runs: a filled dot in the danger color. */
export const recordingActive = style({
  color: 'var(--danger-text)',
})

globalStyle(`${recordingActive} svg`, {
  fill: 'currentColor',
})

/** A menu trigger that shows a short value beside its chevron: `p1 ▾`. */
export const menuTrigger = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  height: '28px',
  padding: '0 var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  whiteSpace: 'nowrap',
})

// --- The To: menu ---

/** The To: menu's trigger, which clips a long agent name. */
export const bindTrigger = style({
  maxWidth: '240px',
  minWidth: 0,
})

export const bindLabel = style({
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  minWidth: 0,
})

/**
 * A branch's heading in the To: menu. Not an overline: a branch name keeps
 * the case that git gives it.
 */
export const branchHeading = style({
  padding: 'var(--space-1) var(--space-3)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

/** A line of a menu that states a fact and does nothing. */
export const menuNote = style({
  padding: 'var(--space-1) var(--space-3)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

// --- Control banner ---

/** The surface shared by the browser control banner. */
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

export const bannerRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
  flexWrap: 'wrap',
})

export const bannerText = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  overflowWrap: 'anywhere',
})

/** The dot before an agent's name. */
export const agentDot = style({
  width: '8px',
  height: '8px',
  flexShrink: 0,
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--primary)',
})

/**
 * A small button of the pane with a label, and an icon or a spinner before
 * it: Take control, Play, Close player.
 */
export const labeledButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

/** The line that describes a JavaScript dialog while an agent controls. */
export const dialogLine = style({
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
})

/** The agent's hand-off request, above the line that says the user controls. */
export const handoffLine = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  minWidth: 0,
  fontWeight: 600,
  overflowWrap: 'anywhere',
})

// --- The page area ---

/** The area below the banner that holds the frame and every status view. */
export const content = style({
  position: 'relative',
  flex: 1,
  minHeight: 0,
  marginTop: 'var(--space-2)',
  backgroundColor: 'var(--muted)',
})

/** The element that receives the pointer and holds the hidden textarea. */
export const viewport = style({
  position: 'absolute',
  inset: 0,
  overflow: 'hidden',
  // The page receives every touch: no host scroll, no host zoom.
  touchAction: 'none',
  outline: 'none',
})

export const canvas = style({
  position: 'absolute',
  inset: 0,
  width: '100%',
  height: '100%',
})

/**
 * The textarea that holds the keyboard focus, so keys, composition and paste
 * have a target. Transparent, but not `display: none`, which takes no focus.
 */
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

/**
 * **Use this element**: the touch picker's button at the tapped element. Its
 * center sits at the place that the viewport computes.
 */
export const useElement = style({
  position: 'absolute',
  zIndex: 1,
  transform: 'translate(-50%, -50%)',
  whiteSpace: 'nowrap',
  boxShadow: 'var(--shadow-medium)',
  touchAction: 'manipulation',
})

// --- The pick popover ---

/**
 * The popover of a pick: a floating card in the page area, at the element.
 * The pane's script places it; its size follows the area, so a small tile
 * scrolls it rather than cutting it off.
 */
export const pickPopover = style({
  position: 'absolute',
  zIndex: 2,
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  width: 'min(420px, calc(100% - 2 * var(--space-2)))',
  maxHeight: 'calc(100% - 2 * var(--space-2))',
  overflowY: 'auto',
  padding: 'var(--space-3)',
  borderRadius: 'var(--radius-large)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  boxShadow: 'var(--shadow-large)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-7)',
})

export const pickHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
})

export const pickTitle = style({
  ...overlineProperties,
})

/** The element line: the role and name, then the ref. */
export const pickElement = style({
  display: 'flex',
  alignItems: 'baseline',
  gap: 'var(--space-3)',
  minWidth: 0,
})

export const pickElementText = style({
  fontWeight: 600,
  overflowWrap: 'anywhere',
  minWidth: 0,
})

export const pickRef = style({
  flexShrink: 0,
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

export const pickSource = style({
  display: 'flex',
  alignItems: 'baseline',
  gap: 'var(--space-1)',
  minWidth: 0,
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  overflowWrap: 'anywhere',
})

/** The `≈` of a source line that the framework's metadata may have made stale. */
export const pickApproximate = style({
  color: 'var(--warning-text)',
  fontWeight: 600,
})

export const pickSourceFile = style({
  minWidth: 0,
  overflowWrap: 'anywhere',
})

export const pickCrop = style({
  alignSelf: 'flex-start',
  maxWidth: '100%',
  maxHeight: '160px',
  objectFit: 'contain',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
})

export const pickNote = style({
  width: '100%',
  minHeight: '64px',
  resize: 'vertical',
})

export const pickActions = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

/**
 * Queue, Steer, and Send: one group at the end of the row. When To: leaves no
 * room, the group wraps to the next line as a whole, so no button sits alone.
 */
export const pickSendButtons = style({
  display: 'flex',
  flexShrink: 0,
  gap: 'var(--space-2)',
  marginLeft: 'auto',
})

export const pickHeaderActions = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

// --- Downloads menu ---

export const downloadRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  paddingRight: 'var(--space-1)',
  minWidth: 0,
})

export const downloadPrimaryButton = style({
  flex: 1,
  minWidth: 0,
})

// --- The start page ---

/** The page area of `about:blank`: the Worker's dev servers, over the blank frame. */
export const startPage = style({
  position: 'absolute',
  inset: 0,
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-4) var(--space-6)',
  backgroundColor: 'var(--muted)',
  overflowY: 'auto',
})

export const startTitle = style({
  margin: 0,
  fontSize: 'var(--text-6)',
  fontWeight: 600,
  color: 'var(--foreground)',
})

export const startNote = style({
  margin: 0,
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
})

export const devServerList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  margin: 0,
  padding: 0,
  listStyle: 'none',
})

/** One server: a row that opens it. */
export const devServer = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-3)',
  width: '100%',
  minWidth: 0,
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  textAlign: 'start',
})

export const devServerAddress = style({
  flexShrink: 0,
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
})

export const artifactTitle = style({
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
})

export const devServerOwner = style({
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  color: 'var(--muted-foreground)',
})

// --- The activity drawer ---

/**
 * The activity drawer: a floating panel on the right of the page area. It
 * overlays the page rather than narrowing it, so opening it never resizes the
 * screencast.
 */
export const activityPanel = style({
  position: 'absolute',
  top: 0,
  right: 0,
  bottom: 0,
  zIndex: 1,
  display: 'flex',
  flexDirection: 'column',
  width: 'min(360px, 100%)',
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

/** An uppercase section label: the drawer's title, and Recordings. */
export const activityHeading = style({
  ...overlineProperties,
  margin: 0,
})

/**
 * The recordings, above the log. They scroll on their own and take at most
 * part of the drawer, so the log always keeps room.
 */
export const recordingsSection = style({
  flexShrink: 0,
  maxHeight: '40%',
  overflowY: 'auto',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderBottom: '1px solid var(--border)',
})

/**
 * The log, which scrolls on its own below the recordings. Its newest entry is
 * last, and the drawer keeps it in view while the user reads at the end.
 */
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

/** One action: the time, the agent and the verb, then the element and the result. */
export const activityEntry = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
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

export const activityAgent = style({
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const activityVerb = style({
  flexShrink: 0,
  marginLeft: 'auto',
  fontFamily: 'var(--font-mono)',
})

/** The element or the origin, with the result, indented under the time. */
export const activityDetail = style({
  paddingLeft: 'var(--space-4)',
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
})

export const activityTarget = style({
  minWidth: 0,
})

/** "ok", or the refusal or the error, which may be a long sentence. */
export const activityResult = style({
  flexShrink: 0,
  marginLeft: 'auto',
  color: 'var(--muted-foreground)',
})

export const activityResultFailed = style({
  flexShrink: 1,
  minWidth: 0,
  color: 'var(--danger-text)',
  overflowWrap: 'anywhere',
})

/** A line that states a fact about the list, such as that it is empty. */
export const activityNote = style({
  margin: 0,
  color: 'var(--muted-foreground)',
})

/** One recording: when and how long, with Play. */
export const recordingRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const recordingLabel = style({
  minWidth: 0,
  fontVariantNumeric: 'tabular-nums',
  overflowWrap: 'anywhere',
})

// --- The recording player ---

/**
 * The player: it replaces the live page until it closes. The page area under
 * it keeps its last picture but decodes no frame meanwhile.
 */
export const player = style({
  position: 'absolute',
  inset: 0,
  zIndex: 3,
  display: 'flex',
  flexDirection: 'column',
  backgroundColor: 'var(--muted)',
})

/** Play, the scrubber, the time, and Close player. */
export const playerBar = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  minWidth: 0,
})

export const playerScrubber = style({
  flex: 1,
  minWidth: '64px',
})

export const playerTime = style({
  flexShrink: 0,
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--muted-foreground)',
  whiteSpace: 'nowrap',
})

/** The area where the recorded frames are drawn, scaled to fit and letterboxed. */
export const playerStage = style({
  position: 'relative',
  flex: 1,
  minHeight: 0,
})

/** The place of a failed read, under the bar; `errorText` gives its color. */
export const playerError = style({
  margin: 0,
  padding: 'var(--space-1) var(--space-3)',
  overflowWrap: 'anywhere',
})

// --- File chooser ---

/** The place of a refusal, under the request; `errorText` gives its color. */
export const chooserError = style({
  margin: 'var(--space-3) 0 0',
  overflowWrap: 'anywhere',
})

export const chooserSourceSwitcher = style({
  marginTop: 'var(--space-3)',
})

export const chooserArtifactPane = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  marginTop: 'var(--space-3)',
})

export const chooserSearchInput = style({
  width: '100%',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  background: 'var(--background)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-7)',
})

export const chooserArtifactList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  maxHeight: '240px',
  overflowY: 'auto',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-small)',
  padding: 'var(--space-1)',
})

export const chooserArtifactRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  width: '100%',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid transparent',
  background: 'transparent',
  color: 'var(--foreground)',
  textAlign: 'left',
  fontSize: 'var(--text-7)',
  cursor: 'pointer',
  selectors: {
    '&:hover:not(:disabled)': {
      background: 'var(--accent)',
    },
  },
})

export const chooserArtifactRowSelected = style({
  background: 'var(--accent)',
  borderColor: 'var(--primary)',
})

export const chooserArtifactMeta = style({
  display: 'flex',
  flexDirection: 'column',
  minWidth: 0,
  flex: 1,
})

export const chooserArtifactTitle = style({
  fontWeight: 500,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const chooserArtifactSub = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const chooserMatchBadge = style({
  padding: '1px 6px',
  borderRadius: 'var(--radius-small)',
  background: 'var(--muted)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
  flexShrink: 0,
})

export const chooserEmpty = style({
  padding: 'var(--space-4)',
  textAlign: 'center',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-7)',
})

export const chooserSelectionSummary = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

export const offlineBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  marginLeft: 'var(--space-2)',
  padding: '1px 6px',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  background: 'var(--muted)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
  fontWeight: 600,
})

export const startArtifactsSection = style({
  flexShrink: 0,
  marginTop: 'var(--space-5)',
  width: '100%',
  maxWidth: '420px',
})

export const startArtifactsSummary = style({
  cursor: 'pointer',
  fontWeight: 600,
  fontSize: 'var(--text-6)',
  color: 'var(--foreground)',
})

// --- Status views ---

/** A status that covers the page area: starting, unavailable, stopped. */
export const statusOverlay = style({
  position: 'absolute',
  inset: 0,
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-3)',
  padding: 'var(--space-6)',
  backgroundColor: 'var(--muted)',
  color: 'var(--muted-foreground)',
  textAlign: 'center',
  overflowY: 'auto',
})

/** The unavailable view: a column of left-aligned text, as the diagram draws it. */
export const unavailable = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  maxWidth: '640px',
  textAlign: 'start',
  color: 'var(--foreground)',
})

export const unavailableTitle = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  margin: 0,
  fontSize: 'var(--text-6)',
  fontWeight: 600,
})

export const statusMessage = style({
  margin: 0,
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const commandRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const command = style({
  flex: 1,
  minWidth: 0,
  margin: 0,
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  overflowX: 'auto',
  userSelect: 'all',
})

export const statusActions = style({
  display: 'flex',
  justifyContent: 'flex-end',
  gap: 'var(--space-2)',
})

/** Container that stacks top-centered page notices without overlap. */
export const noticeStack = style({
  position: 'absolute',
  top: 'var(--space-2)',
  left: '50%',
  transform: 'translateX(-50%)',
  zIndex: 1,
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  gap: 'var(--space-2)',
  maxWidth: 'calc(100% - 2 * var(--space-4))',
  pointerEvents: 'none',
})

/** A status or restart notice inside the top notice stack. */
export const notice = style({
  maxWidth: '100%',
  pointerEvents: 'auto',
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-large)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  boxShadow: 'var(--shadow-medium)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-7)',
})

// --- JavaScript dialog ---

export const dialogMessage = style({
  margin: 0,
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const promptInput = style({
  width: '100%',
  marginTop: 'var(--space-3)',
})
