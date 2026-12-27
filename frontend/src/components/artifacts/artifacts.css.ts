import { globalStyle, style } from '@vanilla-extract/css'
import { CHAT_PAD_RIGHT_VAR, CHAT_RAIL_WIDTH_VAR, TOC_RIGHT_OFFSET_VAR } from '~/components/chat/chatChromeVars'
import { controlReset } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

const ARTIFACT_CARD_BORDER_PX = 1
const ARTIFACT_CARD_BODY_PAD = 'var(--space-3)'

export const artifactCard = style({
  minWidth: 0,
  minHeight: 0,
  border: `${ARTIFACT_CARD_BORDER_PX}px solid var(--border)`,
  borderRadius: 'var(--radius-medium)',
  background: 'var(--card)',
  overflow: 'clip',
  marginBlock: 'var(--space-2)',
})

export const artifactCardHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  minWidth: 0,
  flexWrap: 'wrap',
})

export const artifactCardHeaderBordered = style({
  borderBottom: '1px solid var(--border)',
})

export const artifactCardMeta = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  flex: '1 1 12rem',
})

export const artifactKindBadge = style({
  width: '28px',
  height: '28px',
})

export const artifactCardText = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
})

export const artifactCardTitle = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-7)',
  fontWeight: 600,
  lineHeight: 1.3,
  color: 'var(--foreground)',
  margin: 0,
  minWidth: 0,
})

export const artifactCardSummary = style({
  display: 'flex',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  margin: 0,
  minWidth: 0,
})

export const artifactCardActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
  flexWrap: 'wrap',
})

export const artifactCardBody = style({
  padding: ARTIFACT_CARD_BODY_PAD,
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
  vars: {
    [TOC_RIGHT_OFFSET_VAR]: `max(0px, calc(var(${CHAT_RAIL_WIDTH_VAR}, 0px) - var(${CHAT_PAD_RIGHT_VAR}, 0px) - ${ARTIFACT_CARD_BODY_PAD} - ${ARTIFACT_CARD_BORDER_PX}px))`,
  },
})

export const artifactCardStatus = style({
  padding: 'var(--space-1) var(--space-3)',
  borderTop: '1px solid var(--border)',
  backgroundColor: 'var(--faint)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const artifactGroupHeader = style({
  alignItems: 'flex-start',
  background: 'var(--faint)',
})

export const artifactGroupMeta = style({
  alignItems: 'flex-start',
})

export const artifactGroupBadge = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  flexShrink: 0,
  width: '30px',
  height: '30px',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--primary-subtle)',
  color: 'var(--primary)',
})

export const artifactGroupDescription = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  overflowWrap: 'anywhere',
})

/** One row of thumbnails. The tiles shrink on a narrow card, so the row never wraps or scrolls. */
export const artifactThumbnailStrip = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  margin: 0,
  padding: '10px var(--space-3)',
  listStyle: 'none',
  borderTop: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
  minWidth: 0,
})

export const artifactThumbnailSlot = style({
  flex: '0 1 112px',
  minWidth: 0,
  height: '64px',
  margin: 0,
})

export const artifactThumbnailMoreSlot = style({
  flexShrink: 0,
  height: '64px',
  margin: 0,
})

export const artifactThumbnailTile = style([
  controlReset,
  {
    'display': 'flex',
    'alignItems': 'center',
    'justifyContent': 'center',
    'boxSizing': 'border-box',
    'width': '100%',
    'height': '100%',
    'padding': '3px',
    'overflow': 'hidden',
    'color': 'var(--muted-foreground)',
    'backgroundColor': 'var(--faint)',
    'border': '1px solid var(--border)',
    'borderRadius': 'var(--radius-medium)',
    'cursor': 'pointer',
    'transition': 'border-color var(--transition-fast)',
    ':hover': {
      borderColor: 'var(--primary)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
  },
])

export const artifactThumbnailMore = style([
  artifactThumbnailTile,
  {
    flexDirection: 'column',
    gap: '2px',
    minWidth: '78px',
    padding: '0 var(--space-3)',
    fontSize: 'var(--text-8)',
    fontWeight: 600,
    lineHeight: 1.2,
    whiteSpace: 'nowrap',
    borderStyle: 'dashed',
  },
])

/** The mat of a thumbnail shows around the image, because a screenshot is never cropped. */
export const artifactThumbnailImage = style({
  display: 'block',
  width: '100%',
  height: '100%',
  objectFit: 'contain',
})

export const artifactGroupDisclosure = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: '3px var(--space-3) 3px var(--space-1)',
  borderTop: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const artifactGroupHint = style({
  display: 'flex',
  minWidth: 0,
})

export const artifactGroupTree = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '1px',
  margin: 0,
  padding: '6px 6px var(--space-2)',
  listStyle: 'none',
  borderTop: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
})

export const artifactGroupSubtree = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '1px',
  margin: 0,
  padding: 0,
  listStyle: 'none',
})

export const artifactGroupTreeItem = style({
  margin: 0,
  minWidth: 0,
})

export const artifactGroupTreeRow = style({
  'display': 'flex',
  'alignItems': 'center',
  'minHeight': '26px',
  'minWidth': 0,
  'paddingRight': 'var(--space-1)',
  'borderRadius': 'var(--radius-pill)',
  ':hover': {
    backgroundColor: 'var(--sidebar-hover)',
  },
  ':focus-within': {
    backgroundColor: 'var(--sidebar-hover)',
  },
})

export const artifactGroupTreeMain = style([
  controlReset,
  {
    'display': 'flex',
    'flex': '1 1 auto',
    'alignItems': 'center',
    'gap': '6px',
    'minWidth': 0,
    'minHeight': '26px',
    'padding': '2px var(--space-1)',
    'borderRadius': 'var(--radius-pill)',
    'fontSize': 'var(--text-7)',
    'color': 'var(--foreground)',
    'textAlign': 'left',
    'cursor': 'pointer',
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
  },
])

export const artifactGroupTreeName = style({
  flex: '1 1 auto',
})

export const artifactGroupTreeDetail = style({
  flexShrink: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
})

export const artifactGroupFolderIcon = style({
  color: 'var(--primary)',
})

/** The second action of a row. It keeps its space, so that showing it never moves the row. */
export const artifactGroupTreeAction = style({
  'flexShrink': 0,
  '@media': {
    '(hover: hover)': {
      opacity: 0,
      selectors: {
        [`${artifactGroupTreeRow}:hover &`]: { opacity: 1 },
        [`${artifactGroupTreeRow}:focus-within &`]: { opacity: 1 },
      },
    },
  },
})

export const artifactGroupTreeNote = style({
  margin: 0,
  padding: '2px var(--space-2) 2px 44px',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const artifactGroupTreeFooter = style({
  margin: 0,
  paddingLeft: '18px',
})

export const artifactActionPrimary = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'justifyContent': 'center',
    'gap': 'var(--space-1)',
    'height': '28px',
    'padding': '0 var(--space-2)',
    'borderRadius': 'var(--radius-medium)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 500,
    'backgroundColor': 'var(--primary)',
    'color': 'var(--primary-foreground)',
    'border': '1px solid transparent',
    'whiteSpace': 'nowrap',
    'cursor': 'pointer',
    'transition': 'background-color var(--transition-fast), opacity var(--transition-fast)',
    ':hover': {
      filter: 'brightness(0.94)',
    },
    ':disabled': {
      opacity: 0.55,
      cursor: 'not-allowed',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
  },
])

export const artifactActionOutline = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'justifyContent': 'center',
    'gap': 'var(--space-1)',
    'height': '28px',
    'padding': '0 var(--space-2)',
    'borderRadius': 'var(--radius-medium)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 500,
    'backgroundColor': 'var(--card)',
    'color': 'var(--foreground)',
    'border': '1px solid var(--border)',
    'whiteSpace': 'nowrap',
    'cursor': 'pointer',
    'transition': 'background-color var(--transition-fast), color var(--transition-fast)',
    ':hover': {
      backgroundColor: 'var(--faint)',
    },
    ':disabled': {
      opacity: 0.55,
      cursor: 'not-allowed',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
  },
])

export const artifactActionGhost = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'justifyContent': 'center',
    'gap': 'var(--space-1)',
    'height': '26px',
    'padding': '0 var(--space-2)',
    'borderRadius': 'var(--radius-medium)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 500,
    'backgroundColor': 'transparent',
    'color': 'var(--muted-foreground)',
    'border': '1px solid transparent',
    'whiteSpace': 'nowrap',
    'cursor': 'pointer',
    'transition': 'background-color var(--transition-fast), color var(--transition-fast)',
    ':hover': {
      backgroundColor: 'var(--muted)',
      color: 'var(--foreground)',
    },
    ':disabled': {
      opacity: 0.55,
      cursor: 'not-allowed',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
  },
])

export const artifactOccurrenceFrame = style({
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  overflow: 'hidden',
  marginBlock: 'var(--space-2)',
  minWidth: 0,
})

globalStyle(`${artifactOccurrenceFrame} table`, {
  margin: 0,
})

export const artifactOccurrenceFooter = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  backgroundColor: 'var(--faint)',
  borderTop: '1px solid var(--border)',
  minHeight: '32px',
  flexWrap: 'wrap',
})

export const artifactOccurrenceBar = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'flex-end',
  gap: 'var(--space-1)',
  paddingTop: 'var(--space-1)',
  flexWrap: 'wrap',
})

export const artifactOccurrenceLabel = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const artifactOccurrenceActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  marginLeft: 'auto',
  flexWrap: 'wrap',
})

export const artifactStack = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  minWidth: 0,
})

export const artifactReader = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  height: '100%',
  minWidth: 0,
  minHeight: 0,
  overflow: 'hidden',
})

export const artifactReaderPane = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minWidth: 0,
  minHeight: 0,
  overflow: 'hidden',
})

export const artifactReaderHeader = style({
  'display': 'flex',
  'flexDirection': 'row',
  'alignItems': 'center',
  'justifyContent': 'space-between',
  'flexWrap': 'nowrap',
  'gap': 'var(--space-2)',
  'flexShrink': 0,
  'minHeight': '40px',
  'padding': 'var(--space-1) var(--space-3)',
  'borderBottom': '1px solid var(--border)',
  'background': 'var(--background)',
  'position': 'relative',
  'zIndex': 10,
  'minWidth': 0,
  '@media': {
    [`(max-width: ${breakpoints.md - 1}px)`]: {
      padding: 'var(--space-1) var(--space-2)',
      gap: 'var(--space-1)',
    },
  },
})

export const artifactHeaderLeading = style({
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'minWidth': 0,
  'flex': '1 1 auto',
  '@media': {
    [`(max-width: ${breakpoints.md - 1}px)`]: {
      gap: 'var(--space-1)',
    },
  },
})

export const artifactHeaderTitle = style({
  display: 'flex',
  fontSize: 'var(--text-6)',
  fontWeight: 600,
  lineHeight: 1.25,
  color: 'var(--foreground)',
  margin: 0,
  minWidth: 0,
})

export const artifactHeaderControls = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'nowrap',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const artifactHeaderDivider = style({
  width: '1px',
  height: '16px',
  background: 'var(--border)',
  marginInline: 'var(--space-1)',
  flexShrink: 0,
})

export const artifactStepping = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
})

export const artifactHeaderTextButton = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'gap': 'var(--space-1)',
    'height': '28px',
    'padding': '0 var(--space-2)',
    'borderRadius': 'var(--radius-medium)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 500,
    'color': 'var(--muted-foreground)',
    'whiteSpace': 'nowrap',
    'cursor': 'pointer',
    'transition': 'background-color var(--transition-fast), color var(--transition-fast)',
    ':hover': {
      backgroundColor: 'var(--muted)',
      color: 'var(--foreground)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
  },
])

export const artifactVersionGroup = style({
  display: 'inline-flex',
  alignItems: 'center',
  flexWrap: 'nowrap',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const artifactVersionTrigger = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    gap: 'var(--space-1)',
    height: '24px',
    padding: '0 var(--space-2)',
    fontSize: 'var(--text-8)',
    fontWeight: 500,
    lineHeight: 1,
    color: 'var(--muted-foreground)',
    backgroundColor: 'var(--faint)',
    border: '1px solid var(--border)',
    borderRadius: 'var(--radius-full)',
    whiteSpace: 'nowrap',
    cursor: 'pointer',
    userSelect: 'none',
    selectors: {
      '&:hover': {
        backgroundColor: 'var(--muted)',
        color: 'var(--foreground)',
      },
      '&[aria-expanded="true"]': {
        backgroundColor: 'var(--muted)',
        color: 'var(--foreground)',
      },
    },
  },
])

export const artifactVersionMenu = style({
  minWidth: '16rem',
  maxWidth: 'min(22rem, calc(100vw - var(--space-4) * 2))',
})

export const artifactVersionList = style({
  maxHeight: '16rem',
})

export const artifactVersionOption = style([
  controlReset,
  {
    boxSizing: 'border-box',
    display: 'flex',
    flexDirection: 'column',
    alignItems: 'stretch',
    gap: '2px',
    width: '100%',
    padding: '6px var(--space-3)',
    borderRadius: 0,
    fontSize: 'var(--text-8)',
    lineHeight: 1.35,
    color: 'var(--foreground)',
    textAlign: 'left',
    cursor: 'pointer',
    selectors: {
      '&:hover:not(:disabled)': {
        backgroundColor: 'var(--muted)',
      },
      '&[data-selected="true"]': {
        backgroundColor: 'var(--secondary)',
        color: 'var(--foreground)',
      },
      '&:disabled': {
        opacity: 1,
        cursor: 'default',
      },
    },
  },
])

export const artifactVersionOptionHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
  minWidth: 0,
})

export const artifactVersionOptionLabel = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontWeight: 500,
  whiteSpace: 'nowrap',
  color: 'var(--foreground)',
})

export const artifactVersionOptionMeta = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexShrink: 0,
})

export const artifactVersionOptionTime = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
  flexShrink: 0,
})

export const artifactVersionOptionTitle = style({
  fontSize: 'var(--text-8)',
  fontWeight: 500,
  color: 'var(--foreground)',
})

export const artifactVersionOptionSummary = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  display: '-webkit-box',
  WebkitLineClamp: 2,
  WebkitBoxOrient: 'vertical',
  overflow: 'hidden',
})

export const artifactVersionUpdateButton = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'height': '24px',
    'padding': '0 var(--space-2)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 500,
    'color': 'var(--primary)',
    'backgroundColor': 'var(--accent)',
    'border': '1px solid var(--border)',
    'borderRadius': 'var(--radius-full)',
    'whiteSpace': 'nowrap',
    'cursor': 'pointer',
    ':hover': {
      filter: 'brightness(0.97)',
    },
  },
])

export const artifactReaderStage = style({
  position: 'relative',
  flex: 1,
  minWidth: 0,
  minHeight: 0,
  display: 'flex',
  flexDirection: 'column',
  overflow: 'hidden',
})

export const artifactDocumentContent = style({
  minWidth: 0,
})

export const artifactReaderBody = style({
  flex: 1,
  minWidth: 0,
  minHeight: 0,
  overflow: 'auto',
  padding: 'var(--space-3)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

export const artifactSource = style({
  margin: 0,
  minWidth: 0,
  overflowX: 'auto',
})

export const artifactToolbar = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  alignItems: 'center',
  minWidth: 0,
})

export const artifactScroll = style({
  overflow: 'auto',
  maxHeight: 'min(65vh, 36rem)',
  minWidth: 0,
  minHeight: 0,
})

/**
 * Horizontal-only scroll container for inline chat tables and SVG graphs so
 * vertical wheel and vertical 1-finger touch scroll always belong to the chat
 * transcript.
 */
export const artifactScrollX = style({
  overflowX: 'auto',
  overflowY: 'hidden',
  touchAction: 'pan-x pan-y',
  minWidth: 0,
  minHeight: 0,
})

export const artifactTableCell = style({
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const artifactTableSortButton = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'gap': 'var(--space-1)',
    'fontSize': 'inherit',
    'fontWeight': 600,
    'color': 'var(--muted-foreground)',
    'cursor': 'pointer',
    'padding': 0,
    ':hover': {
      color: 'var(--foreground)',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
      borderRadius: 'var(--radius-small)',
    },
  },
])

export const artifactTableCellWithAction = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  maxWidth: '100%',
})

export const artifactToolbarMeta = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
})

export const artifactSelectedRow = style({
  background: 'var(--accent)',
})

export const artifactPanZoomTab = style({
  flex: 1,
  minHeight: '20rem',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
})

export const artifactPanZoomInline = style({
  minHeight: '14rem',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
  selectors: {
    '&&': {
      height: 'min(50vh, 24rem)',
    },
  },
})

export const artifactPdfStage = style({
  display: 'flex',
  justifyContent: 'center',
  alignItems: 'flex-start',
  overflow: 'auto',
  padding: 'var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
  minHeight: '16rem',
})

export const artifactCompareShell = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  flex: 1,
  minHeight: 0,
  minWidth: 0,
})

export const artifactCompareBar = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--faint)',
  fontSize: 'var(--text-8)',
})

export const artifactCompareGroup = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const artifactCompareDelta = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const artifactCompareOpacity = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  color: 'var(--muted-foreground)',
})

export const artifactCompareFrame = style({
  position: 'relative',
  display: 'inline-block',
  lineHeight: 0,
  userSelect: 'none',
})

export const artifactCompareLayer = style({
  display: 'block',
  width: '100%',
  height: '100%',
  objectFit: 'contain',
  pointerEvents: 'none',
})

export const artifactCompareOverlayLayer = style({
  position: 'absolute',
  inset: 0,
  width: '100%',
  height: '100%',
  objectFit: 'contain',
  pointerEvents: 'none',
})

export const artifactCompareDivider = style({
  position: 'absolute',
  top: 0,
  bottom: 0,
  width: '24px',
  transform: 'translateX(-50%)',
  cursor: 'ew-resize',
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  touchAction: 'none',
  zIndex: 2,
})

export const artifactCompareDividerLine = style({
  width: '2px',
  height: '100%',
  backgroundColor: 'var(--primary)',
  boxShadow: '0 0 0 1px var(--background)',
})

export const artifactCompareDividerKnob = style({
  position: 'absolute',
  width: '20px',
  height: '28px',
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--primary)',
  color: 'var(--primary-foreground)',
  border: '2px solid var(--background)',
  boxShadow: 'var(--shadow-small)',
})

export const artifactCompareSplit = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-3)',
})

export const artifactCompareSplitPane = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})

export const artifactCompareSplitCaption = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-mono)',
  textAlign: 'center',
})
