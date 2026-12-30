import { globalStyle, style } from '@vanilla-extract/css'
import { touchScrollContain } from '~/styles/popover.css'
import { chipBase, clippedText, controlReset, overlineProperties } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

export const narrowLauncher = '(width < 560px)'
const compactLauncher = '(width <= 540px)'
const safeAreaBottom = 'env(safe-area-inset-bottom, 0px)'

export const panel = style({
  containerType: 'inline-size',
  display: 'flex',
  flexDirection: 'column',
  flex: '1 1 auto',
  width: '100%',
  minWidth: 0,
  minHeight: 0,
  overflow: 'auto',
  overscrollBehavior: 'contain',
  color: 'var(--foreground)',
  background: 'var(--background)',
  overflowWrap: 'anywhere',
  // Beat Oat's `@layer components` `[role="tabpanel"]` padding and `fade-in-up`
  // fill-mode transform (same reason as SettingsPanel styles): top padding
  // otherwise pushes centered compact-tile launchers below vertical center, and
  // the retained transform breaks `position: fixed` popovers on close.
  paddingTop: 0,
  paddingLeft: 'env(safe-area-inset-left, 0px)',
  paddingRight: 'env(safe-area-inset-right, 0px)',
  paddingBottom: safeAreaBottom,
  scrollPaddingBottom: `calc(${safeAreaBottom} + var(--space-1))`,
  animation: 'none',
})

const contentLayout = style({
  'display': 'flex',
  'flexDirection': 'column',
  'alignItems': 'stretch',
  'gap': 'var(--space-3)',
  'margin': 'clamp(0px, 3vh, 32px) auto var(--space-3)',
  'paddingBlock': 'var(--space-4)',
  '@container': {
    [narrowLauncher]: {
      paddingBlock: 'var(--space-3)',
      marginBlock: 'var(--space-1)',
    },
    [compactLauncher]: {
      gap: 'var(--space-2)',
      paddingBlock: 'var(--space-2)',
    },
  },
  'selectors': {
    // Keep the top header below the center overlay's top-right close button on short or narrow viewports.
    '[data-full="true"] &': {
      marginTop: 'clamp(var(--space-6), 3vh, 32px)',
    },
  },
})

export const content = style([contentLayout, {
  'width': 'min(100%, 720px)',
  'paddingInline': 'var(--space-3)',
  '@container': { [narrowLauncher]: { paddingInline: 'var(--space-2)' } },
}])

const footerColumn = style({
  'width': 'min(100%, 700px)',
  'paddingInline': 'var(--space-4)',
  '@container': { [narrowLauncher]: { paddingInline: 'var(--space-2)' } },
})

export const footerAlignedContent = style([contentLayout, footerColumn])

globalStyle(`${content} [data-testid="launcher-send-hint"], ${content} [data-testid="terminal-send-hint"]`, {
  '@container': {
    [compactLauncher]: {
      display: 'none',
    },
  },
})

export const header = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  minWidth: 0,
})

export const heading = style({
  margin: 0,
  fontSize: 'var(--text-5)',
  fontWeight: 'var(--font-semibold)',
  lineHeight: 1.25,
  letterSpacing: '-0.015em',
  color: 'var(--foreground)',
})

export const draftContext = style({
  ...overlineProperties,
  display: 'block',
  marginBottom: 'var(--space-1)',
})

export const headingRow = style([
  heading,
  {
    flex: '1 0 100%',
  },
])

export const headerActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
  marginInlineStart: 'auto',
})

export const headerAction = style([
  chipBase,
  {
    'gap': 'var(--space-1)',
    'padding': 'var(--space-1) var(--space-2)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 'var(--font-medium)',
    'borderRadius': 'var(--radius-medium)',
    'border': '1px solid transparent',
    ':hover': {
      borderColor: 'var(--border)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
  },
])

export const headerIconAction = style([
  chipBase,
  {
    'width': '28px',
    'height': '28px',
    'justifyContent': 'center',
    'borderRadius': 'var(--radius-medium)',
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
  },
])

export const line = style({
  'display': 'flex',
  'flexWrap': 'wrap',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'minWidth': 0,
  '@container': {
    '(width <= 319px)': { flexDirection: 'column', alignItems: 'stretch' },
  },
})

/** Borderless fieldset used only for native `disabled` inheritance. */
export const form = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  minWidth: 0,
  border: 0,
  padding: 0,
  margin: 0,
})

/** Prompt editor wrapper carrying the shared MarkdownEditor and keyboard hint. */
export const composerField = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const terminalCommandHint = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  lineHeight: 1.35,
  marginInlineEnd: 'auto',
})

export const hint = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.35,
})

/** Flat Warm Precision card for grouped launcher sections. */
export const card = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  padding: 'var(--space-3)',
  minWidth: 0,
  overflowWrap: 'anywhere',
})

export const section = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const sectionOverline = style({
  ...overlineProperties,
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  margin: 0,
})

export const compactActionButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  padding: 'var(--space-1) var(--space-2)',
  minHeight: '28px',
})

/** Header bar inside the desktop folder popover showing the active path and Remove action. */
export const folderPopoverHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  flexShrink: 0,
  minWidth: 0,
})

/** Active path strip inside the mobile full-height folder dialog. */
export const folderDialogCurrentStrip = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderTop: '1px solid var(--border)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--faint)',
  flexShrink: 0,
  minWidth: 0,
})

/** Segmented Quick / Browse switch bar inside the mobile folder dialog. */
export const folderDialogTabs = style({
  display: 'flex',
  alignItems: 'center',
  padding: 'var(--space-2) var(--space-3)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  flexShrink: 0,
})

export const folderPickerErrorWrap = style({
  padding: 'var(--space-2) var(--space-3) 0',
  flexShrink: 0,
})

/** Main horizontal split inside the desktop folder popover. */
export const folderPopoverBody = style({
  display: 'flex',
  flex: 1,
  minHeight: 0,
  minWidth: 0,
  overflow: 'hidden',
})

/** Responsive two-pane folder picker inside the inline attached panel. */
export const inlineFolderSplit = style({
  'display': 'flex',
  'height': 'clamp(340px, 48dvh, 440px)',
  'minWidth': 0,
  'border': '1px solid var(--border)',
  'borderRadius': 'var(--radius-medium)',
  'backgroundColor': 'var(--card)',
  'overflow': 'hidden',
  '@container': {
    [narrowLauncher]: {
      flexDirection: 'column',
      height: 'auto',
      overflow: 'visible',
    },
  },
})

/** Left quick-folder sidebar inside the desktop popover and wide inline picker. */
export const quickRail = style({
  'width': 'clamp(210px, 34%, 252px)',
  'flexShrink': 0,
  'borderInlineEnd': '1px solid var(--border)',
  'backgroundColor': 'var(--faint)',
  'display': 'flex',
  'flexDirection': 'column',
  'minHeight': 0,
  'minWidth': 0,
  '@container': {
    [narrowLauncher]: {
      width: '100%',
      borderInlineEnd: 0,
      borderBottom: '1px solid var(--border)',
    },
  },
})

/** Full-height Quick tab pane inside the mobile folder dialog. */
export const mobileQuickPane = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: 0,
  minWidth: 0,
  backgroundColor: 'var(--faint)',
})

/** Independently scrollable list of Pinned and Recent sections inside the rail or mobile Quick tab. */
export const quickRailScroll = style([
  touchScrollContain,
  {
    display: 'flex',
    flexDirection: 'column',
    gap: 'var(--space-2)',
    flex: 1,
    minHeight: 0,
    minWidth: 0,
    overflowY: 'auto',
    padding: 'var(--space-2) 0',
  },
])

/** Pinned Scratch actions anchored to the bottom of the quick rail or mobile Quick tab. */
export const quickRailScratch = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  padding: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  flexShrink: 0,
})

export const quickRailScratchAction = style([
  controlReset,
  {
    'boxSizing': 'border-box',
    'display': 'flex',
    'alignItems': 'center',
    'gap': 'var(--space-2)',
    'width': '100%',
    'padding': 'var(--space-1) var(--space-2)',
    'borderRadius': 'var(--radius-medium)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 'var(--font-medium)',
    'lineHeight': 1.35,
    'color': 'var(--foreground)',
    'cursor': 'pointer',
    'transition': 'background-color var(--transition-fast)',
    ':hover': {
      backgroundColor: 'var(--muted)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
    ':disabled': {
      opacity: 0.55,
      cursor: 'default',
    },
    '@media': {
      [`(max-width: ${breakpoints.sm - 1}px)`]: {
        padding: 'var(--space-2)',
      },
    },
  },
])

/** Right Browse pane (desktop) or Browse tab body (mobile) hosting DirectorySelector + pinned footer. */
export const browsePane = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minWidth: 0,
  minHeight: 0,
  backgroundColor: 'var(--card)',
})

export const browseBody = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minWidth: 0,
  minHeight: 0,
  padding: 'var(--space-2) var(--space-3) 0',
})

/** Browse body inside `inlineFolderSplit`: fills the split height on wide tiles and takes an explicit height when stacked. */
export const inlineBrowseBody = style([
  browseBody,
  {
    '@container': {
      [narrowLauncher]: {
        flex: 'none',
        height: 'clamp(260px, 44dvh, 360px)',
      },
    },
  },
])

export const browseFooter = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'flex-end',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  padding: 'var(--space-2) var(--space-3)',
  marginTop: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  flexShrink: 0,
})

export const folderIdentity = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flex: '1 1 0',
  minWidth: 0,
})

export const folderIcon = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const path = style({
  flex: '1 1 auto',
  minWidth: 0,
  overflowWrap: 'anywhere',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-7)',
  lineHeight: 1.4,
  color: 'var(--foreground)',
})

export const folderActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const scratchBanner = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const scratchTitle = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
})

export const subtleNote = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  lineHeight: 1.45,
})

export const newWorkspaceNote = style([subtleNote, {
  display: 'flex',
  alignItems: 'baseline',
  gap: 'var(--space-2)',
}])

export const newWorkspaceNoteIcon = style({
  flexShrink: 0,
  alignSelf: 'center',
  color: 'var(--primary)',
})

export const picker = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const pickerFooter = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'flex-end',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const quickFoldersList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const suggestionColumn = style({
  display: 'flex',
  flexDirection: 'column',
  minWidth: 0,
})

export const quickSectionOverline = style({
  ...overlineProperties,
  display: 'block',
  margin: 0,
  padding: '0 var(--space-3) var(--space-1)',
})

export const quickRow = style([
  controlReset,
  {
    'boxSizing': 'border-box',
    'display': 'flex',
    'alignItems': 'flex-start',
    'justifyContent': 'flex-start',
    'gap': 'var(--space-2)',
    'width': '100%',
    'minWidth': 0,
    'padding': 'var(--space-1) var(--space-3)',
    'textAlign': 'left',
    'backgroundColor': 'transparent',
    'color': 'var(--foreground)',
    'cursor': 'pointer',
    'transition': 'background-color var(--transition-fast)',
    ':hover': {
      backgroundColor: 'var(--muted)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
    'selectors': {
      '&[data-active="true"]': {
        backgroundColor: 'var(--secondary)',
      },
    },
    '@media': {
      [`(max-width: ${breakpoints.sm - 1}px)`]: {
        padding: 'var(--space-2) var(--space-3)',
      },
    },
  },
])

export const suggestionText = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '1px',
  minWidth: 0,
  flex: '1 1 0',
})

export const suggestionName = style([
  clippedText,
  {
    fontFamily: 'var(--font-sans)',
    fontSize: 'var(--text-7)',
    fontWeight: 'var(--font-medium)',
    color: 'var(--foreground)',
    lineHeight: 1.3,
  },
])

export const suggestionPath = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  lineHeight: 1.3,
})

export const suggestionIconSlot = style({
  display: 'inline-flex',
  alignItems: 'center',
  fontSize: 'var(--text-7)',
  height: '1.3em',
  flexShrink: 0,
})

export const suggestionIcon = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const suggestionToggle = style([
  chipBase,
  {
    'alignSelf': 'flex-start',
    'marginInlineStart': 'var(--space-2)',
    'marginTop': 'var(--space-1)',
    'padding': 'var(--space-1) var(--space-2)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 'var(--font-medium)',
    'color': 'var(--muted-foreground)',
    'borderRadius': 'var(--radius-medium)',
    'border': '1px solid transparent',
    ':hover': {
      color: 'var(--foreground)',
      borderColor: 'var(--border)',
      backgroundColor: 'var(--card)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
  },
])

export const inventoryRow = style({
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'minWidth': 0,
  '@container': {
    [narrowLauncher]: {
      flexDirection: 'column',
      alignItems: 'stretch',
    },
  },
})

export const inventoryAge = style([subtleNote, {
  flexShrink: 0,
  whiteSpace: 'nowrap',
}])

export const inventoryPathButton = style({
  display: 'flex',
  alignItems: 'flex-start',
  justifyContent: 'flex-start',
  gap: 'var(--space-2)',
  flex: '1 1 0',
  width: '100%',
  maxWidth: '100%',
  minWidth: 0,
  padding: 'var(--space-2)',
  textAlign: 'left',
  height: 'auto',
  backgroundColor: 'var(--card)',
  whiteSpace: 'normal',
  overflowWrap: 'anywhere',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.4,
})

export const scratchInventoryTriggerRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  paddingTop: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
  flexShrink: 0,
})

export const scratchInventoryTriggerBar = style([
  scratchInventoryTriggerRow,
  {
    padding: 'var(--space-2) var(--space-3)',
    backgroundColor: 'var(--card)',
  },
])

export const subtleGhostAction = style([
  chipBase,
  {
    'gap': 'var(--space-1)',
    'padding': 'var(--space-1) var(--space-2)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 'var(--font-medium)',
    'borderRadius': 'var(--radius-medium)',
    'border': '1px solid transparent',
    ':hover': {
      borderColor: 'var(--border)',
      backgroundColor: 'var(--background)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
  },
])

export const forkCard = style([
  card,
  {
    gap: 'var(--space-2)',
  },
])

export const forkTitle = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  margin: 0,
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
})

export const alertBanner = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  margin: 0,
  padding: 'var(--space-2) var(--space-3)',
  fontSize: 'var(--text-7)',
  lineHeight: 1.45,
  color: 'var(--danger-text)',
  backgroundColor: 'color-mix(in oklab, var(--danger) 8%, var(--card))',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
})

export const statusBanner = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  margin: 0,
  padding: 'var(--space-2) var(--space-3)',
  fontSize: 'var(--text-7)',
  lineHeight: 1.45,
  color: 'var(--foreground)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
})

export const actions = style([
  line,
  {
    justifyContent: 'flex-end',
    paddingBlock: 'var(--space-1)',
    backgroundColor: 'var(--background)',
  },
])

export const choices = style({
  'display': 'grid',
  'gridTemplateColumns': 'repeat(2, minmax(0, 1fr))',
  'gap': 'var(--space-3)',
  '@container': {
    [narrowLauncher]: { gridTemplateColumns: 'minmax(0, 1fr)' },
  },
})

export const pendingRow = style({
  'display': 'flex',
  'alignItems': 'center',
  'justifyContent': 'space-between',
  'gap': 'var(--space-2)',
  'paddingTop': 'var(--space-2)',
  'borderTop': '1px solid var(--border)',
  'minWidth': 0,
  '@container': {
    [narrowLauncher]: {
      flexDirection: 'column',
      alignItems: 'stretch',
    },
  },
  '@media': {
    '(width <= 559px)': {
      flexDirection: 'column',
      alignItems: 'stretch',
    },
  },
})

export const pendingDetails = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
  flex: '1 1 0',
  overflowWrap: 'anywhere',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const pendingTitle = style({
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
})

/** Bottom band anchoring the Tip of the Day strip directly above the quiet utility footer. */
export const bottomBand = style([footerColumn, {
  'margin': 'auto auto 0',
  'paddingBlock': 'var(--space-2) var(--space-4)',
  'display': 'flex',
  'flexDirection': 'column',
  'gap': 'var(--space-2)',
  'minWidth': 0,
  '@container': { [narrowLauncher]: { paddingBottom: 'var(--space-3)' } },
}])

/** Hide Tip of the Day on narrow workspace split tiles while keeping it on the welcome screen. */
export const workspaceTip = style({
  '@container': {
    [narrowLauncher]: {
      display: 'none',
    },
  },
})

/** Quiet single-row utility bar anchored at the bottom of the New Tab view. */
export const footer = style({
  width: '100%',
  minWidth: 0,
})

export const footerInner = style({
  'paddingTop': 'var(--space-3)',
  'borderTop': '1px solid var(--border)',
  'display': 'flex',
  'flexDirection': 'row',
  'flexWrap': 'wrap',
  'alignItems': 'center',
  'justifyContent': 'space-between',
  'gap': 'var(--space-2) var(--space-3)',
  'minWidth': 0,
  '@container': {
    [narrowLauncher]: {
      flexDirection: 'column',
      alignItems: 'center',
      gap: 'var(--space-2)',
    },
  },
})

export const footerLinks = style({
  'display': 'flex',
  'flexWrap': 'wrap',
  'alignItems': 'center',
  'justifyContent': 'flex-end',
  'gap': 'var(--space-1)',
  'minWidth': 0,
  '@container': {
    [narrowLauncher]: {
      justifyContent: 'center',
    },
  },
})

export const footerLink = style({
  'display': 'inline-flex',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'padding': 'var(--space-1) var(--space-2)',
  'minHeight': '28px',
  'border': 'none',
  'borderRadius': 'var(--radius-small)',
  'backgroundColor': 'transparent',
  'color': 'var(--muted-foreground)',
  'fontFamily': 'inherit',
  'fontSize': 'var(--text-8)',
  'fontWeight': 'var(--font-medium)',
  'lineHeight': 1.35,
  'textDecoration': 'none',
  'cursor': 'pointer',
  'transition': 'color var(--transition-fast), background-color var(--transition-fast)',
  ':hover': {
    color: 'var(--foreground)',
    backgroundColor: 'var(--faint)',
    textDecoration: 'none',
  },
  ':focus-visible': {
    outline: '2px solid var(--ring)',
    outlineOffset: '2px',
  },
})

export const footerExternalIcon = style({
  opacity: 0.65,
  marginInlineStart: '-2px',
})

/** Centered compact launcher shown when a split/grid tile is too small for the full form. */
export const compactTile = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  justifyContent: 'safe center',
  flex: '1 1 auto',
  gap: 'var(--space-2)',
  padding: 'var(--space-2)',
  minWidth: 0,
  minHeight: 0,
  overflow: 'auto',
  textAlign: 'center',
})

export const compactTileTitle = style({
  margin: 0,
  maxWidth: '100%',
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
  lineHeight: 1.25,
  textWrap: 'balance',
})

export const compactTileActions = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-1)',
  maxWidth: '100%',
})

export const compactTileButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-1)',
  padding: 'var(--space-1) var(--space-2)',
  minHeight: '30px',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  whiteSpace: 'nowrap',
  maxWidth: '100%',
})

export const compactTileHint = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  lineHeight: 1.3,
})

export const restoreChipRow = style({
  display: 'flex',
  alignItems: 'center',
  minWidth: 0,
})

export const restoreChip = style({
  display: 'inline-flex',
  alignItems: 'center',
  maxWidth: '100%',
  minWidth: 0,
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  overflow: 'hidden',
})

export const restoreChipAction = style([
  chipBase,
  {
    'gap': 'var(--space-1)',
    'padding': 'var(--space-1) var(--space-2)',
    'minHeight': '28px',
    'minWidth': 0,
    'fontSize': 'var(--text-8)',
    'fontWeight': 'var(--font-medium)',
    'color': 'var(--muted-foreground)',
    'borderRadius': 0,
    ':hover': {
      color: 'var(--foreground)',
      backgroundColor: 'var(--muted)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
  },
])

export const restoreChipIcon = style({
  flexShrink: 0,
})

export const restoreChipText = clippedText

export const restoreChipDismiss = style([
  chipBase,
  {
    'width': '28px',
    'height': '28px',
    'justifyContent': 'center',
    'flexShrink': 0,
    'color': 'var(--muted-foreground)',
    'borderRadius': 0,
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
  },
])

/** A checkbox with its label in the panel of the options. */
export const checkOption = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const optionAdvice = style({
  marginBlockStart: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})
