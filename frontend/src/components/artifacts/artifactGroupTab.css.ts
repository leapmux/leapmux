import { style } from '@vanilla-extract/css'
import { resizeHandleSelectors } from '~/styles/resizeHandle'
import { controlReset } from '~/styles/shared.css'
import { sidebarRowSurface } from '~/styles/tokens'

export const groupRoot = style({
  display: 'flex',
  flex: 1,
  flexDirection: 'column',
  height: '100%',
  minWidth: 0,
  minHeight: 0,
  overflow: 'hidden',
  background: 'var(--background)',
})

export const groupSplit = style({
  display: 'flex',
  flex: 1,
  minWidth: 0,
  minHeight: 0,
})

export const treePane = style({
  display: 'flex',
  flexDirection: 'column',
  flexShrink: 0,
  minWidth: 0,
  minHeight: 0,
  overflow: 'hidden',
  backgroundColor: 'var(--card)',
  borderRight: '1px solid var(--border)',
})

export const treeResizer = style({
  position: 'relative',
  flexShrink: 0,
  boxSizing: 'border-box',
  width: '4px',
  margin: '0 -2px',
  zIndex: 5,
  cursor: 'col-resize',
  touchAction: 'none',
  outline: 'none',
  selectors: {
    ...resizeHandleSelectors('horizontal'),
    '&:focus-visible::before': {
      background: 'var(--primary)',
      width: '2px',
    },
  },
})

export const treeHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexShrink: 0,
  minHeight: '40px',
  padding: 'var(--space-1) var(--space-2) var(--space-1) var(--space-3)',
  borderBottom: '1px solid var(--border)',
})

export const treeTitle = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  fontSize: 'var(--text-7)',
  fontWeight: 600,
  color: 'var(--foreground)',
})

export const treeMeta = style({
  margin: 0,
  padding: 'var(--space-2) var(--space-3) var(--space-1)',
  fontSize: 'var(--text-8)',
  fontWeight: 600,
  color: 'var(--muted-foreground)',
})

export const treeBody = style({
  flex: 1,
  minHeight: 0,
  overflowY: 'auto',
  padding: '0 6px var(--space-2)',
})

export const treeList = style({
  margin: 0,
  padding: 0,
  listStyle: 'none',
})

export const treeItem = style({
  margin: 0,
  minWidth: 0,
  outline: 'none',
})

export const treeRow = style({
  'position': 'relative',
  'isolation': 'isolate',
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'minWidth': 0,
  'minHeight': '28px',
  'marginBottom': '1px',
  'padding': '2px var(--space-2)',
  'borderRadius': 'var(--radius-pill)',
  'fontSize': 'var(--text-chrome)',
  'letterSpacing': 'var(--tracking-chrome)',
  'color': 'var(--sidebar-text)',
  'cursor': 'pointer',
  'userSelect': 'none',
  '@media': {
    '(hover: hover)': {
      selectors: {
        '&:hover': sidebarRowSurface('var(--sidebar-hover)'),
      },
    },
  },
  'selectors': {
    [`${treeItem}:focus-visible > &`]: {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
  },
})

export const treeRowSelected = style({
  ...sidebarRowSurface('var(--sidebar-selected)'),
  '@media': {
    '(hover: hover)': {
      selectors: {
        '&:hover': sidebarRowSurface('var(--sidebar-selected-hover)'),
      },
    },
  },
})

export const treeToggle = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    flexShrink: 0,
    width: '16px',
    height: '20px',
    cursor: 'pointer',
  },
])

export const treeName = style({
  flex: '1 1 auto',
})

export const treeDetail = style({
  flexShrink: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--sidebar-meta)',
  fontVariantNumeric: 'tabular-nums',
})

export const entryIcon = style({
  color: 'var(--muted-foreground)',
})

/** The second action of a subgroup. It keeps its space, so that showing it never moves the row. */
export const treeAction = style({
  'flexShrink': 0,
  '@media': {
    '(hover: hover)': {
      opacity: 0,
      selectors: {
        [`${treeRow}:hover &`]: { opacity: 1 },
        [`${treeItem}:focus-visible > ${treeRow} &`]: { opacity: 1 },
        '&:focus-visible': { opacity: 1 },
      },
    },
  },
})

export const detailPane = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minWidth: 0,
  minHeight: 0,
  outline: 'none',
})

export const overviewHeader = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexShrink: 0,
  minHeight: '40px',
  minWidth: 0,
  padding: 'var(--space-1) var(--space-3)',
  borderBottom: '1px solid var(--border)',
})

export const overviewHeaderLeading = style({
  display: 'flex',
  flex: '1 1 10rem',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const overviewHeaderActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const breadcrumbNav = style({
  display: 'flex',
  minWidth: 0,
})

export const breadcrumb = style({
  display: 'flex',
  alignItems: 'center',
  gap: '2px',
  minWidth: 0,
  margin: 0,
  padding: 0,
  listStyle: 'none',
  fontSize: 'var(--text-7)',
})

export const breadcrumbItem = style({
  display: 'flex',
  alignItems: 'center',
  gap: '2px',
  minWidth: 0,
  margin: 0,
  color: 'var(--muted-foreground)',
  selectors: {
    '&:last-child': {
      flexShrink: 1,
    },
  },
})

export const breadcrumbLink = style([
  controlReset,
  {
    'display': 'flex',
    'minWidth': 0,
    'padding': '2px var(--space-1)',
    'borderRadius': 'var(--radius-small)',
    'fontSize': 'var(--text-7)',
    'color': 'var(--muted-foreground)',
    'cursor': 'pointer',
    ':hover': {
      backgroundColor: 'var(--muted)',
      color: 'var(--foreground)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
  },
])

/** The way back to the gallery stands out, because it is the most common way out of an artifact. */
export const breadcrumbHome = style([
  breadcrumbLink,
  {
    flexShrink: 0,
    fontWeight: 500,
    color: 'var(--primary)',
    backgroundColor: 'var(--primary-subtle)',
  },
])

export const breadcrumbCurrent = style({
  display: 'flex',
  minWidth: 0,
  margin: 0,
  padding: '2px var(--space-1)',
  fontSize: 'var(--text-7)',
  fontWeight: 600,
  lineHeight: 1.25,
  color: 'var(--foreground)',
})

export const overviewBody = style({
  flex: 1,
  minWidth: 0,
  minHeight: 0,
  overflow: 'auto',
  padding: 'var(--space-4)',
  containerType: 'inline-size',
})

export const overviewTitleRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'flex-start',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
})

export const overviewTitleText = style({
  flex: '1 1 16rem',
  minWidth: 0,
})

export const overviewTitle = style({
  margin: 0,
  fontSize: 'var(--text-5)',
  fontWeight: 600,
  lineHeight: 1.3,
  color: 'var(--foreground)',
  overflowWrap: 'anywhere',
})

export const overviewSummary = style({
  margin: '2px 0 0',
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
})

export const overviewControls = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  flexShrink: 0,
})

export const filterRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-1)',
  marginBlock: 'var(--space-3)',
})

export const filterChip = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'height': '24px',
    'padding': '0 var(--space-3)',
    'borderRadius': 'var(--radius-full)',
    'border': '1px solid var(--border)',
    'backgroundColor': 'var(--card)',
    'fontSize': 'var(--text-8)',
    'color': 'var(--muted-foreground)',
    'whiteSpace': 'nowrap',
    'cursor': 'pointer',
    ':hover': {
      color: 'var(--foreground)',
      backgroundColor: 'var(--muted)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
    'selectors': {
      '&[aria-pressed="true"]': {
        borderColor: 'var(--primary-border)',
        backgroundColor: 'var(--primary-subtle)',
        color: 'var(--primary)',
        fontWeight: 600,
      },
    },
  },
])

export const sectionLabel = style({
  margin: 'var(--space-4) 0 var(--space-2)',
  fontSize: 'var(--text-8)',
  fontWeight: 600,
  color: 'var(--muted-foreground)',
})

export const notice = style({
  margin: '0 0 var(--space-3)',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--muted)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

/** A message between the header and the content. */
export const tabNotice = style({
  flexShrink: 0,
  margin: 0,
  padding: 'var(--space-1) var(--space-3)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--muted)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
})

export const emptyMessage = style({
  padding: 'var(--space-6) var(--space-4)',
  textAlign: 'center',
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const cardGrid = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(auto-fill, minmax(min(100%, 14rem), 1fr))',
  gap: 'var(--space-3)',
  margin: 0,
  padding: 0,
  listStyle: 'none',
})

export const cardSlot = style({
  position: 'relative',
  minWidth: 0,
  margin: 0,
})

export const card = style([
  controlReset,
  {
    'display': 'flex',
    'flexDirection': 'column',
    'width': '100%',
    'height': '100%',
    'minWidth': 0,
    'overflow': 'hidden',
    'textAlign': 'left',
    'borderRadius': 'var(--radius-large)',
    'border': '1px solid var(--border)',
    'backgroundColor': 'var(--card)',
    'cursor': 'pointer',
    'transition': 'border-color var(--transition-fast)',
    ':hover': {
      borderColor: 'var(--primary-border)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
  },
])

/** The second action of a subgroup card lies over the card, because a button cannot hold a button. */
export const cardAction = style({
  'position': 'absolute',
  'top': 'var(--space-2)',
  'right': 'var(--space-2)',
  'backgroundColor': 'var(--background)',
  'border': '1px solid var(--border)',
  '@media': {
    '(hover: hover)': {
      opacity: 0,
      selectors: {
        [`${cardSlot}:hover &`]: { opacity: 1 },
        [`${cardSlot}:focus-within &`]: { opacity: 1 },
      },
    },
  },
})

export const previewMat = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  boxSizing: 'border-box',
  width: '100%',
  aspectRatio: '16 / 10',
  minHeight: 0,
  padding: 'var(--space-2)',
  overflow: 'hidden',
  backgroundColor: 'var(--faint)',
  borderBottom: '1px solid var(--border)',
  color: 'var(--muted-foreground)',
})

export const previewSheet = style({
  position: 'relative',
  boxSizing: 'border-box',
  width: '100%',
  height: '100%',
  overflow: 'hidden',
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.45,
  color: 'var(--muted-foreground)',
})

/** Fade the last line, because the excerpt continues in the artifact. */
export const previewFade = style({
  selectors: {
    '&::after': {
      content: '""',
      position: 'absolute',
      insetInline: 0,
      bottom: 0,
      height: '2.5rem',
      background: 'linear-gradient(transparent, var(--background))',
    },
  },
})

export const previewHeading = style({
  display: 'block',
  fontWeight: 600,
  color: 'var(--foreground)',
  overflowWrap: 'anywhere',
})

export const previewLine = style({
  display: 'block',
  overflowWrap: 'anywhere',
})

export const previewCode = style({
  display: 'block',
  fontFamily: 'var(--font-mono)',
  whiteSpace: 'pre',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
})

export const previewBadge = style({
  display: 'inline-block',
  marginBottom: 'var(--space-1)',
  padding: '0 var(--space-1)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--secondary)',
  fontWeight: 500,
})

export const previewTable = style({
  display: 'table',
  width: '100%',
  tableLayout: 'fixed',
  borderCollapse: 'collapse',
  fontFamily: 'var(--font-mono)',
})

export const previewTableRow = style({
  display: 'table-row',
})

export const previewTableCell = style({
  display: 'table-cell',
  padding: '2px var(--space-1)',
  borderBottom: '1px solid var(--border)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  color: 'var(--foreground)',
})

export const previewTableHeader = style({
  color: 'var(--muted-foreground)',
  fontWeight: 600,
})

export const previewChart = style({
  display: 'block',
  width: '100%',
  height: 'calc(100% - 1.5rem)',
  color: 'var(--primary)',
})

export const previewChrome = style({
  display: 'flex',
  alignItems: 'center',
  gap: '4px',
  margin: 'calc(-1 * var(--space-2)) calc(-1 * var(--space-2)) var(--space-2)',
  padding: '4px var(--space-2)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
})

export const previewChromeDot = style({
  flexShrink: 0,
  width: '6px',
  height: '6px',
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--border)',
})

export const mosaic = style({
  display: 'grid',
  gridTemplateColumns: 'minmax(0, 1fr) minmax(0, 1fr)',
  gridAutoRows: 'minmax(0, 1fr)',
  gap: '4px',
  width: '100%',
  height: '100%',
})

export const mosaicCell = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  minWidth: 0,
  minHeight: 0,
  overflow: 'hidden',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
})

export const mosaicLabel = style([
  mosaicCell,
  {
    borderStyle: 'dashed',
    backgroundColor: 'transparent',
    fontSize: 'var(--text-8)',
    fontWeight: 600,
  },
])

export const mosaicWide = style({
  gridColumn: '1 / -1',
})

export const cardFooter = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  width: '100%',
  boxSizing: 'border-box',
  minWidth: 0,
  padding: 'var(--space-2) var(--space-3)',
})

export const cardFooterRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const cardName = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
  fontSize: 'var(--text-7)',
  fontWeight: 600,
  color: 'var(--foreground)',
})

export const cardMeta = style({
  display: 'flex',
  minWidth: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
})

export const entryList = style({
  margin: 0,
  padding: 0,
  listStyle: 'none',
  borderTop: '1px solid var(--border)',
})

export const entryListItem = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  margin: 0,
  minWidth: 0,
  borderBottom: '1px solid var(--border)',
})

export const entryListMain = style([
  controlReset,
  {
    'display': 'flex',
    'flex': '1 1 auto',
    'alignItems': 'center',
    'gap': 'var(--space-2)',
    'minWidth': 0,
    'minHeight': '36px',
    'padding': 'var(--space-1) var(--space-2)',
    'textAlign': 'left',
    'fontSize': 'var(--text-7)',
    'color': 'var(--foreground)',
    'cursor': 'pointer',
    ':hover': {
      backgroundColor: 'var(--faint)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
  },
])

export const entryListName = style({
  flex: '1 1 auto',
})

export const entryListDetail = style({
  flexShrink: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
})

/** The kind, the size and the age. A narrow pane has no room for them beside the name. */
export const entryListMeta = style({
  'flexShrink': 0,
  'fontSize': 'var(--text-8)',
  'color': 'var(--muted-foreground)',
  'fontVariantNumeric': 'tabular-nums',
  '@container': {
    '(max-width: 480px)': {
      display: 'none',
    },
  },
})

export const mobileBar = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  flexShrink: 0,
  padding: 'var(--space-2)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
})

export const mobileBarRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  minWidth: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const mobileTrigger = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})
