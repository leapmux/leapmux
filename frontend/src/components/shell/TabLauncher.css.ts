import { globalStyle, style } from '@vanilla-extract/css'
import { chipBase, overlineProperties } from '~/styles/shared.css'

export const narrowLauncher = '(width < 560px)'
export const compactLauncher = '(width <= 540px)'
export const iconOnlyLauncher = '(width <= 460px)'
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
  // fill-mode transform (same reason as SettingsPanel.css.ts): top padding
  // otherwise pushes centered compact-tile launchers below vertical center, and
  // the retained transform breaks `position: fixed` popovers on close.
  paddingTop: 0,
  paddingLeft: 'env(safe-area-inset-left, 0px)',
  paddingRight: 'env(safe-area-inset-right, 0px)',
  paddingBottom: safeAreaBottom,
  animation: 'none',
})

export const content = style({
  'display': 'flex',
  'flexDirection': 'column',
  'alignItems': 'stretch',
  'gap': 'var(--space-3)',
  'margin': 'clamp(0px, 3vh, 32px) auto var(--space-3)',
  'width': 'min(100%, 720px)',
  'padding': 'var(--space-4) var(--space-3)',
  '@container': {
    [narrowLauncher]: {
      padding: 'var(--space-3) var(--space-2)',
      marginBlock: 'var(--space-1)',
    },
    [compactLauncher]: {
      gap: 'var(--space-2)',
      padding: 'var(--space-2)',
    },
  },
  'selectors': {
    // Keep the top header below the center overlay's top-right close button on short or narrow viewports.
    '[data-full="true"] &': {
      marginTop: 'clamp(var(--space-6), 3vh, 32px)',
    },
  },
})

globalStyle(`${content} [data-testid="launcher-send-hint"]`, {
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

export const headerTitleGroup = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const heading = style({
  margin: 0,
  fontSize: 'var(--text-4)',
  fontWeight: 'var(--font-semibold)',
  letterSpacing: '-0.02em',
  lineHeight: 1.25,
  color: 'var(--foreground)',
})

export const draftBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--muted-foreground)',
  backgroundColor: 'var(--secondary)',
  borderRadius: 'var(--radius-small)',
  padding: '2px var(--space-2)',
  lineHeight: 1.3,
  whiteSpace: 'nowrap',
})

export const headerActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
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

export const composerHint = style({
  'display': 'flex',
  'alignItems': 'center',
  'justifyContent': 'flex-end',
  'paddingInline': 'var(--space-1)',
  '@container': {
    [narrowLauncher]: { display: 'none' },
  },
  '@media': {
    '(pointer: coarse)': { display: 'none' },
  },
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

export const sectionHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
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

/** One directory row inside the Working folders card. */
export const folderRow = style({
  'display': 'flex',
  'alignItems': 'center',
  'justifyContent': 'space-between',
  'gap': 'var(--space-2)',
  'minWidth': 0,
  '@container': {
    [narrowLauncher]: {
      flexDirection: 'column',
      alignItems: 'stretch',
    },
  },
})

export const folderRowDivided = style([
  folderRow,
  {
    paddingTop: 'var(--space-2)',
    borderTop: '1px solid var(--border)',
  },
])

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

export const roleBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--muted-foreground)',
  backgroundColor: 'var(--secondary)',
  borderRadius: 'var(--radius-small)',
  padding: '1px var(--space-2)',
  lineHeight: 1.4,
  whiteSpace: 'nowrap',
  flexShrink: 0,
})

export const folderActions = style({
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'flexShrink': 0,
  '@container': {
    [narrowLauncher]: {
      flexWrap: 'wrap',
    },
  },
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

export const picker = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
  overflow: 'auto',
})

export const pickerFooter = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'flex-end',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

/** Warm Precision collapsible card (`<details>`). */
export const disclosure = style({
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  margin: 0,
  padding: 0,
  minWidth: 0,
  overflow: 'hidden',
})

globalStyle(`${disclosure} > summary`, {
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--foreground)',
  cursor: 'pointer',
  margin: 0,
  backgroundColor: 'transparent',
  borderRadius: 0,
})

globalStyle(`${disclosure}[open] > summary`, {
  borderBottom: '1px solid var(--border)',
})

export const disclosureHeading = style({
  ...overlineProperties,
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const disclosureTitle = style({
  flexShrink: 0,
})

const disclosureSummaryBase = style({
  marginLeft: 'auto',
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  fontSize: 'var(--text-8)',
  lineHeight: 1.4,
})

export const disclosureSummaryHint = style([
  disclosureSummaryBase,
  {
    fontWeight: 'var(--font-normal)',
    color: 'var(--muted-foreground)',
  },
])

export const disclosureSummaryActive = style([
  disclosureSummaryBase,
  {
    fontWeight: 'var(--font-medium)',
    color: 'var(--primary)',
    backgroundColor: 'color-mix(in oklab, var(--primary) 10%, var(--background))',
    border: '1px solid color-mix(in oklab, var(--primary) 24%, var(--border))',
    borderRadius: 'var(--radius-small)',
    padding: '1px var(--space-2)',
  },
])

export const disclosureSummaryError = style([
  disclosureSummaryBase,
  {
    fontWeight: 'var(--font-medium)',
    color: 'var(--danger)',
    backgroundColor: 'color-mix(in oklab, var(--danger) 10%, var(--background))',
    border: '1px solid color-mix(in oklab, var(--danger) 30%, var(--border))',
    borderRadius: 'var(--radius-small)',
    padding: '1px var(--space-2)',
  },
])

export const disclosureBody = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  margin: 0,
  padding: 'var(--space-3)',
  minWidth: 0,
})

export const suggestionGrid = style({
  'display': 'grid',
  'gridTemplateColumns': 'repeat(auto-fit, minmax(220px, 1fr))',
  'gap': 'var(--space-3)',
  'minWidth': 0,
  '@container': {
    [narrowLauncher]: {
      gridTemplateColumns: 'minmax(0, 1fr)',
    },
  },
})

export const suggestionGridInPicker = style([
  suggestionGrid,
  {
    paddingBottom: 'var(--space-3)',
    borderBottom: '1px solid var(--border)',
  },
])

export const suggestionColumn = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const suggestionButton = style({
  display: 'flex',
  alignItems: 'flex-start',
  justifyContent: 'flex-start',
  gap: 'var(--space-2)',
  width: '100%',
  maxWidth: '100%',
  minWidth: 0,
  padding: 'var(--space-2)',
  textAlign: 'left',
  height: 'auto',
  backgroundColor: 'var(--card)',
  selectors: {
    '&[data-active="true"]': {
      borderColor: 'var(--primary)',
      backgroundColor: 'color-mix(in oklab, var(--primary) 8%, var(--card))',
    },
  },
})

export const suggestionText = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '1px',
  minWidth: 0,
  flex: '1 1 0',
})

export const suggestionName = style({
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--foreground)',
  lineHeight: 1.3,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const suggestionPath = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  lineHeight: 1.3,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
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

export const inventoryPathButton = style([
  suggestionButton,
  {
    flex: '1 1 0',
    alignItems: 'flex-start',
    whiteSpace: 'normal',
    overflowWrap: 'anywhere',
    fontFamily: 'var(--font-mono)',
    fontSize: 'var(--text-8)',
    lineHeight: 1.4,
  },
])

export const scratchInventoryTriggerRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  paddingTop: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
})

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
  borderInlineStart: '3px solid var(--danger)',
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
  borderInlineStart: '3px solid var(--primary)',
  borderRadius: 'var(--radius-medium)',
})

export const actions = style([
  line,
  {
    'justifyContent': 'flex-end',
    'paddingBlock': 'var(--space-1)',
    'backgroundColor': 'var(--background)',
    '@container': {
      [narrowLauncher]: { flexDirection: 'column', alignItems: 'stretch' },
    },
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
export const bottomBand = style({
  'margin': 'auto auto 0',
  'width': 'min(100%, 700px)',
  'padding': 'var(--space-2) var(--space-4) var(--space-4)',
  'display': 'flex',
  'flexDirection': 'column',
  'gap': 'var(--space-2)',
  'minWidth': 0,
  '@container': {
    [narrowLauncher]: {
      padding: 'var(--space-2) var(--space-2) var(--space-3)',
    },
  },
})

/** Hide Tip of the Day on narrow workspace split tiles while keeping it on the welcome screen. */
export const workspaceTip = style({
  '@container': {
    [narrowLauncher]: {
      display: 'none',
    },
  },
})

/** Quiet single-row utility bar anchored at the bottom of the New tab view. */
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
  justifyContent: 'center',
  flex: '1 1 auto',
  gap: 'var(--space-2)',
  padding: 'var(--space-2)',
  minWidth: 0,
  minHeight: 0,
  overflow: 'hidden',
  textAlign: 'center',
})

export const compactTileHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
  maxWidth: '100%',
})

export const compactTileTitle = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
  whiteSpace: 'nowrap',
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
