import { globalStyle, style } from '@vanilla-extract/css'
import { diffContainer } from '~/components/chat/diff/diffStyles.css'
import { codeViewContainer } from '~/components/chat/markdownEditor/codeViewStyles.css'
import * as viewer from '~/components/common/ViewerHeader.css'
import { codeTypography } from '~/styles/codeBlock'
import { controlReset } from '~/styles/shared.css'
import { floatingToolbarButtonSize, iconButtonHover } from '~/styles/tokens'
import * as diffMode from './DiffModeToolbar.css'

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

// Remove border/margin from diff views when used inside the file viewer.
globalStyle(`${content} ${diffContainer}`, {
  border: 'none',
  borderRadius: 0,
  marginTop: 0,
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

export const largeFileWindowBanner = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-3)',
  backgroundColor: 'var(--lm-warning-subtle)',
  borderBottom: '1px solid var(--border)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
  flexShrink: 0,
})

export const largeFileWindowBackButton = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    padding: '2px var(--space-2)',
    borderRadius: 'var(--radius-medium)',
    border: '1px solid var(--border)',
    backgroundColor: 'var(--background)',
    color: 'var(--foreground)',
    fontSize: 'var(--text-8)',
    fontWeight: 500,
    whiteSpace: 'nowrap',
    cursor: 'pointer',
    selectors: {
      '&:hover': {
        backgroundColor: 'var(--accent)',
      },
    },
  },
])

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

// Container for views that have a render/source toggle (markdown, SVG)
export const toggleViewContainer = style({
  position: 'relative',
  height: '100%',
  overflow: 'hidden',
})

export const fileHeader = style({
  containerType: 'inline-size',
})

// Allow the file actions to stay beside the title when the version
// selector needs a row of its own.
globalStyle(`.${fileHeader} .${viewer.controls}`, {
  display: 'contents',
})

const secondRow = { order: 1, marginInline: 'auto' }

globalStyle(`.${fileHeader} .${diffMode.toolbar}`, {
  'maxWidth': '100%',
  '@container': {
    '(max-width: 22rem)': secondRow,
  },
})

// The two extra comparison buttons need more room than the base selector.
globalStyle(`.${fileHeader} .${diffMode.toolbar}:has(.${diffMode.separator})`, {
  '@container': {
    '(max-width: 34rem)': secondRow,
  },
})

globalStyle(`.${fileHeader} .${diffMode.toolbarButton}`, {
  '@container': {
    '(max-width: 24rem)': { paddingInline: 'var(--space-1)' },
  },
})

export const fileActions = style({
  display: 'flex',
  flexWrap: 'wrap',
  maxWidth: '100%',
  justifyContent: 'flex-end',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const viewToggle = style({
  display: 'flex',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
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

export const markdownContainer = style({
  boxSizing: 'border-box',
  padding: 'var(--space-4)',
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

export const splitPaneStage = style({
  flex: 1,
  minWidth: 0,
  minHeight: 0,
  height: '100%',
  position: 'relative',
  display: 'flex',
  flexDirection: 'column',
  overflow: 'hidden',
})

export const splitPane = style({
  flex: 1,
  overflow: 'auto',
  minWidth: 0,
  minHeight: 0,
})

export const splitDivider = style({
  width: '1px',
  backgroundColor: 'var(--border)',
  flexShrink: 0,
})

export const splitPaneMarkdown = style({
  boxSizing: 'border-box',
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
