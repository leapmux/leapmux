import { globalStyle, style } from '@vanilla-extract/css'
import { diffContainer } from '~/components/chat/diff/diffStyles.css'
import { codeViewContainer } from '~/components/chat/markdownEditor/codeViewStyles.css'
import { codeTypography } from '~/styles/codeBlock'
import { controlReset } from '~/styles/shared.css'
import { breakpoints, floatingToolbarButtonSize, iconButtonHover } from '~/styles/tokens'

/** The container of the floating bar, so that its parts can adapt to a narrow tile. */
export const fileViewerTopBarContainer = 'file-viewer-top-bar'

/** The height of the floating bar, which wraps to two rows in a narrow tile. `FileViewer` measures it. */
export const topBarHeightVar = '--file-viewer-top-bar-height'
/** The room that the bar takes above the first line of the file. */
const topBarClearance = `calc(var(${topBarHeightVar}, ${floatingToolbarButtonSize}) + var(--space-2) * 2)`

export const container = style({
  display: 'flex',
  flexDirection: 'column',
  height: '100%',
  overflow: 'hidden',
  position: 'relative',
})

/** The file and its status bar, above the bar of a review. */
export const body = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: 0,
  position: 'relative',
})

export const content = style({
  flex: 1,
  overflow: 'auto',
  minHeight: 0,
})

export const htmlControls = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
})

export const htmlPreviewBody = style({
  padding: '0 var(--space-3) var(--space-3)',
})

// Marker class applied to `content` when an outer floating toolbar is visible.
export const hasFloatingToolbar = style({})

// Clear the floating top bar when HTML controls render inside FileViewer.
globalStyle(`${hasFloatingToolbar} ${htmlControls}`, {
  paddingTop: topBarClearance,
})

// Remove border/margin from diff views when used inside the file viewer.
globalStyle(`${content} ${diffContainer}`, {
  border: 'none',
  borderRadius: 0,
  marginTop: 0,
})

// Add toolbar clearance to diff views when an outer toolbar is present.
globalStyle(`${hasFloatingToolbar} ${diffContainer}`, {
  paddingTop: topBarClearance,
})

export const statusBar = style({
  position: 'absolute',
  bottom: 'var(--space-2)',
  right: 'var(--space-3)',
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  pointerEvents: 'none',
  opacity: 0.9,
})

export const statusMeta = style({
  whiteSpace: 'nowrap',
})

export const truncationWarning = style({
  color: 'var(--warning-text)',
  whiteSpace: 'nowrap',
})

export const loadingState = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  height: '100%',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-7)',
})

export const errorState = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  height: '100%',
  color: 'var(--danger-text)',
  fontSize: 'var(--text-7)',
  padding: 'var(--space-4)',
  textAlign: 'center',
})

/**
 * Full-pane wrapper for the UnsupportedFileView fallback. Mirrors the
 * terminal/agent `startupErrorPane` pattern: centered title + body +
 * actions, no card chrome.
 */
export const unsupportedPane = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-2)',
  height: '100%',
  width: '100%',
  padding: 'var(--space-4)',
  textAlign: 'center',
  color: 'var(--muted-foreground)',
  boxSizing: 'border-box',
})

/** Line under the title carrying the filename and formatted size. */
export const unsupportedMeta = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  wordBreak: 'break-all',
})

/** Centered label + checkbox row rendered below the action buttons. */
export const unsupportedRevealRow = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  marginTop: 'var(--space-2)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  cursor: 'pointer',
  userSelect: 'none',
})

/**
 * Status-bar variant that opts back in to pointer events for the
 * "Show download view" toggle. The default `statusBar` has
 * `pointerEvents: none` so it doesn't block file-viewer interactions.
 */
export const statusBarInteractive = style({
  pointerEvents: 'auto',
})

export const statusActionButton = style([
  controlReset,
  {
    cursor: 'pointer',
    color: 'var(--foreground)',
    textDecoration: 'underline',
    selectors: {
      '&:focus-visible': {
        outline: '2px solid var(--ring, var(--foreground))',
        outlineOffset: '2px',
      },
    },
  },
])

export const hexScroll = style({
  height: '100%',
  overflow: 'auto',
})

export const hexContainer = style({
  ...codeTypography,
  fontSize: 'var(--text-8)',
  lineHeight: 1.5,
  paddingInline: 'var(--space-2)',
  whiteSpace: 'pre',
  width: 'max-content',
  marginInline: 'auto',
})

export const hexOffset = style({
  color: 'var(--faint-foreground)',
  userSelect: 'none',
})

export const hexSeparator = style({
  color: 'var(--faint-foreground)',
  userSelect: 'none',
})

export const hexAscii = style({
  color: 'var(--muted-foreground)',
})

export const textViewContainer = style({
  height: '100%',
  overflow: 'auto',
})

// Add toolbar clearance to code view when an outer toolbar is present
// (direct child only — excludes text views nested inside toggleViewContainer).
globalStyle(`${hasFloatingToolbar} > ${textViewContainer} ${codeViewContainer}`, {
  paddingTop: topBarClearance,
})

// Container for views that have a render/source toggle (markdown, SVG)
export const toggleViewContainer = style({
  position: 'relative',
  height: '100%',
  overflow: 'auto',
})

// Single coordinated floating chrome bar at the top of the file viewer.
// Hosting `DiffModeToolbar` and `floatingTopRight` inside one wrapping flex
// container guarantees they never overlap at any pane width.
export const floatingTopBar = style({
  position: 'absolute',
  top: 'var(--space-2)',
  left: 'var(--space-3)',
  right: 'var(--space-3)',
  zIndex: 10,
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'flex-end',
  gap: 'var(--space-2)',
  pointerEvents: 'none',
  containerType: 'inline-size',
  containerName: fileViewerTopBarContainer,
})

// Right-hand cluster inside `floatingTopBar` that hosts the optional view-mode
// toggle row, the artifact promotion trigger, and the file-actions menu.
export const floatingTopRight = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexShrink: 0,
  maxWidth: '100%',
  pointerEvents: 'auto',
})

// Segmented view-mode toggle row. Placement is owned by the parent
// `floatingTopRight` slot; this style only handles the segmented-button
// chrome.
export const viewToggle = style({
  'display': 'flex',
  'borderRadius': 'var(--radius-small)',
  'border': '1px solid var(--border)',
  'backgroundColor': 'var(--card)',
  'opacity': 0.8,
  'transition': 'opacity var(--transition)',
  ':hover': {
    opacity: 1,
  },
})

export const viewToggleButton = style([
  controlReset,
  {
    boxSizing: 'border-box',
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'center',
    width: floatingToolbarButtonSize,
    height: floatingToolbarButtonSize,
    cursor: 'pointer',
    color: 'var(--muted-foreground)',
    transition: 'color 0.1s, background-color 0.1s',
    selectors: {
      '&:first-child': {
        borderRadius: 'var(--radius-small) 0 0 var(--radius-small)',
      },
      '&:last-child': {
        borderRadius: '0 var(--radius-small) var(--radius-small) 0',
      },
      '&:hover': iconButtonHover,
    },
  },
])

export const viewToggleActive = style({
  'backgroundColor': 'var(--accent)',
  ':hover': { backgroundColor: 'var(--accent)' },
  'color': 'var(--foreground)',
})

export const artifactMenuTrigger = style([
  controlReset,
  {
    'boxSizing': 'border-box',
    'display': 'inline-flex',
    'alignItems': 'center',
    'justifyContent': 'center',
    'gap': 'var(--space-1)',
    'height': floatingToolbarButtonSize,
    'paddingInline': 'var(--space-2)',
    'borderRadius': 'var(--radius-small)',
    'border': '1px solid var(--border)',
    'backgroundColor': 'var(--card)',
    'color': 'var(--muted-foreground)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 500,
    'whiteSpace': 'nowrap',
    'cursor': 'pointer',
    'opacity': 0.85,
    'transition': 'opacity var(--transition), color 0.1s, background-color 0.1s',
    ':hover': {
      opacity: 1,
      color: 'var(--foreground)',
    },
    ':disabled': {
      opacity: 0.5,
      cursor: 'not-allowed',
    },
    'selectors': {
      '&:focus-visible': {
        outline: '2px solid var(--ring, var(--foreground))',
        outlineOffset: '2px',
      },
    },
    '@container': {
      [`${fileViewerTopBarContainer} (max-width: ${breakpoints.sm - 1}px)`]: {
        width: floatingToolbarButtonSize,
        paddingInline: 0,
      },
    },
  },
])

export const artifactMenuTriggerLabel = style({
  '@container': {
    [`${fileViewerTopBarContainer} (max-width: ${breakpoints.sm - 1}px)`]: {
      display: 'none',
    },
  },
})

export const markdownContainer = style({
  boxSizing: 'border-box',
  padding: `${topBarClearance} var(--space-4) var(--space-4)`,
  overflow: 'auto',
  height: '100%',
  vars: {
    '--md-highlight-bleed-start': 'var(--space-4)',
    '--md-highlight-bleed-end': 'var(--space-4)',
    '--md-highlight-radius': '0px',
  },
})

// Side-by-side split view
export const splitContainer = style({
  display: 'flex',
  height: '100%',
})

export const splitPane = style({
  flex: 1,
  overflow: 'auto',
  minWidth: 0,
})

export const splitDivider = style({
  width: '1px',
  backgroundColor: 'var(--border)',
  flexShrink: 0,
})

export const splitPaneMarkdown = style({
  padding: 'var(--space-4)',
  vars: {
    '--md-highlight-bleed-start': 'var(--space-4)',
    '--md-highlight-bleed-end': 'var(--space-4)',
    '--md-highlight-radius': '0px',
  },
})

export const splitPaneSource = style({})

// Remove border and margin from code view inside the file viewer or a split
// pane, keeping overflow visible so the outer container holds the scrollbar at
// its edge. Pierre's `--diffs-gap-block` owns vertical padding for both read
// and diff views.
globalStyle(`${textViewContainer} ${codeViewContainer}, ${splitPane} ${codeViewContainer}`, {
  border: 'none',
  borderRadius: 0,
  marginTop: 0,
  overflow: 'visible',
})

// Add toolbar clearance inside toggleViewContainer (ViewToggle always present).
globalStyle(`${toggleViewContainer} ${splitPaneMarkdown}`, {
  paddingTop: topBarClearance,
})

globalStyle(`${toggleViewContainer} ${splitPane} ${codeViewContainer}`, {
  paddingTop: topBarClearance,
})

globalStyle(`${toggleViewContainer} > ${textViewContainer} ${codeViewContainer}`, {
  paddingTop: topBarClearance,
})
