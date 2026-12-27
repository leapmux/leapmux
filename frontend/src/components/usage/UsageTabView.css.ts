import { style, styleVariants } from '@vanilla-extract/css'
import { floatingCardSurface } from '~/styles/popover.css'
import { controlReset, overlineProperties } from '~/styles/shared.css'

export const usageContainer = 'usage-dashboard'

export const usageRoot = style({
  containerType: 'inline-size',
  containerName: usageContainer,
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  height: '100%',
  minWidth: 0,
  minHeight: 0,
  overflow: 'hidden',
  backgroundColor: 'var(--background)',
  color: 'var(--foreground)',
})

export const scrollBody = style({
  'flex': 1,
  'minWidth': 0,
  'minHeight': 0,
  'overflowY': 'auto',
  'overflowX': 'hidden',
  'padding': 'var(--space-4) var(--space-5) var(--space-5)',
  '@container': {
    [`${usageContainer} (max-width: 480px)`]: {
      padding: 'var(--space-3)',
    },
  },
})

export const tabular = style({
  fontVariantNumeric: 'tabular-nums',
})

export const mono = style({
  fontFamily: 'var(--font-mono)',
})

export const mutedText = style({
  color: 'var(--muted-foreground)',
})

export const piiRedacted = style({
  display: 'inline-block',
  padding: '0 var(--space-1)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--secondary)',
  color: 'var(--muted-foreground)',
  userSelect: 'none',
})

// Header & filter bars
export const topRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  marginBottom: 'var(--space-3)',
})

export const titleBlock = style({
  display: 'flex',
  alignItems: 'baseline',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  minWidth: 0,
})

export const viewTitle = style({
  margin: 0,
  fontSize: 'var(--text-6)',
  fontWeight: 'var(--font-semibold)',
  letterSpacing: '-0.01em',
  color: 'var(--foreground)',
})

export const rangeCaption = style([
  tabular,
  {
    fontSize: 'var(--text-8)',
    color: 'var(--muted-foreground)',
  },
])

export const topActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const filterRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  paddingBottom: 'var(--space-3)',
  marginBottom: 'var(--space-3)',
  borderBottom: '1px solid var(--border)',
})

export const outlineToggle = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  lineHeight: 'var(--leading-normal)',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
  color: 'var(--foreground)',
  cursor: 'pointer',
  whiteSpace: 'nowrap',
  transition: 'background-color var(--transition-fast), border-color var(--transition-fast)',
  selectors: {
    '&:hover:not(:disabled)': {
      backgroundColor: 'var(--faint)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
    '&:disabled': {
      opacity: 0.5,
      cursor: 'not-allowed',
    },
  },
})

export const outlineToggleActive = style({
  borderColor: 'var(--primary)',
  color: 'var(--primary)',
  backgroundColor: 'var(--primary-subtle)',
  selectors: {
    '&:hover:not(:disabled)': {
      backgroundColor: 'var(--primary-subtle)',
    },
  },
})

export const workerHealth = style({
  'marginLeft': 'auto',
  'display': 'inline-flex',
  'alignItems': 'center',
  'flexWrap': 'wrap',
  'gap': 'var(--space-1)',
  'fontSize': 'var(--text-section-header)',
  'color': 'var(--muted-foreground)',
  '@container': {
    [`${usageContainer} (max-width: 480px)`]: {
      marginLeft: 0,
      width: '100%',
    },
  },
})

export const workerPill = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: '2px var(--space-2)',
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-section-header)',
  lineHeight: 1.3,
})

export const workerPillButton = style([
  controlReset,
  workerPill,
  {
    cursor: 'pointer',
    transition: 'background-color var(--transition-fast), border-color var(--transition-fast)',
    selectors: {
      '&:hover': {
        backgroundColor: 'var(--secondary)',
        color: 'var(--foreground)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '1px',
      },
    },
  },
])

export const workerPillExcluded = style({
  opacity: 0.55,
  textDecoration: 'line-through',
})

export const dot = style({
  width: '7px',
  height: '7px',
  borderRadius: 'var(--radius-full)',
  display: 'inline-block',
  flexShrink: 0,
})

export const dotOk = style({ backgroundColor: 'var(--success)' })
export const dotMuted = style({ backgroundColor: 'var(--muted-foreground)' })

// Inline banners (custom range, scan consent, status notices)
export const inlineBanner = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  marginBottom: 'var(--space-3)',
  borderRadius: 'var(--radius-large)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
})

export const bannerContent = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  minWidth: 0,
  flex: 1,
})

export const bannerRow = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

export const bannerActions = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  flexShrink: 0,
})

export const consentCheckboxGrid = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(auto-fill, minmax(150px, 1fr))',
  gap: 'var(--space-1) var(--space-3)',
  paddingTop: 'var(--space-2)',
  marginTop: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
  width: '100%',
})

export const consentCheckboxLabel = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  cursor: 'pointer',
  userSelect: 'none',
})

export const dateInput = style([
  tabular,
  {
    fontFamily: 'var(--font-mono)',
    fontSize: 'var(--text-8)',
    color: 'var(--foreground)',
    backgroundColor: 'var(--background)',
    border: '1px solid var(--input)',
    borderRadius: 'var(--radius-medium)',
    padding: 'var(--space-1) var(--space-2)',
    width: '126px',
    selectors: {
      '&:focus-visible': {
        outline: 'none',
        borderColor: 'var(--ring)',
      },
    },
  },
])

// Section headings & flat cards
export const overline = style({
  ...overlineProperties,
  margin: 0,
})

export const sectionHead = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  marginBottom: 'var(--space-2)',
})

export const sectionMeta = style({
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
})

export const panelCard = style({
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  padding: 'var(--space-3)',
  marginBottom: 'var(--space-4)',
  minWidth: 0,
})

// Tightest Active Limits strip
export const limitsStrip = style({
  'display': 'grid',
  'gridTemplateColumns': 'repeat(auto-fit, minmax(210px, 1fr))',
  'gap': 'var(--space-2)',
  'marginBottom': 'var(--space-4)',
  '@container': {
    [`${usageContainer} (max-width: 480px)`]: {
      gridTemplateColumns: 'minmax(0, 1fr)',
    },
  },
})

export const limitMini = style([
  controlReset,
  {
    boxSizing: 'border-box',
    display: 'flex',
    flexDirection: 'column',
    gap: 'var(--space-1)',
    backgroundColor: 'var(--card)',
    border: '1px solid var(--border)',
    borderRadius: 'var(--radius-large)',
    padding: 'var(--space-2) var(--space-3)',
    cursor: 'pointer',
    textAlign: 'left',
    color: 'var(--foreground)',
    minWidth: 0,
    transition: 'background-color var(--transition-fast)',
    selectors: {
      '&:hover': {
        backgroundColor: 'var(--faint)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '1px',
      },
    },
  },
])

export const limitMiniTop = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const limitMiniName = style({
  fontWeight: 'var(--font-semibold)',
  fontSize: 'var(--text-8)',
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flex: '1 1 auto',
  minWidth: 0,
})

export const limitMiniPct = style([
  tabular,
  {
    fontWeight: 'var(--font-semibold)',
    fontSize: 'var(--text-8)',
    flexShrink: 0,
  },
])

export const toneWarnText = style({ color: 'var(--warning-text)' })
export const toneDangerText = style({ color: 'var(--danger-text)' })
export const toneSuccessText = style({ color: 'var(--success-text)' })

// Quota Meter (reused by UsageTabView and sidebar/popover surfaces)
export const meterRoot = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  minWidth: 0,
  width: '100%',
})

export const meterHeader = style({
  display: 'flex',
  alignItems: 'baseline',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-8)',
  minWidth: 0,
})

export const meterTrack = style({
  position: 'relative',
  height: '7px',
  backgroundColor: 'var(--secondary)',
  borderRadius: 'var(--radius-full)',
  overflow: 'visible',
  width: '100%',
})

export const meterTrackCompact = style({
  height: '5px',
})

export const meterFill = style({
  height: '100%',
  borderRadius: 'var(--radius-full)',
  backgroundColor: 'var(--primary)',
  transition: 'width var(--transition-fast)',
})

export const meterFillWarn = style({
  backgroundColor: 'var(--warning)',
})

export const meterFillDanger = style({
  backgroundColor: 'var(--danger)',
})

export const meterFillStale = style({
  backgroundColor: 'var(--muted-foreground)',
  opacity: 0.45,
})

export const paceTickWrap = style({
  position: 'absolute',
  top: '-2px',
  bottom: '-2px',
  width: '8px',
  transform: 'translateX(-50%)',
  display: 'flex',
  alignItems: 'stretch',
  justifyContent: 'center',
  cursor: 'default',
})

export const paceTickBar = style({
  width: '2px',
  backgroundColor: 'var(--usage-pace-tick)',
  borderRadius: '1px',
})

export const meterSub = style([
  tabular,
  {
    display: 'flex',
    alignItems: 'center',
    justifyContent: 'space-between',
    gap: 'var(--space-2)',
    fontSize: 'var(--text-section-header)',
    color: 'var(--muted-foreground)',
    minWidth: 0,
  },
])

// Pooled multi-account bar
export const pooledTrack = style({
  display: 'flex',
  gap: '3px',
  height: '20px',
  borderRadius: 'var(--radius-pill)',
  overflow: 'hidden',
  backgroundColor: 'var(--secondary)',
  padding: '2px',
})

export const pooledSeg = style({
  position: 'relative',
  height: '100%',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--muted)',
  overflow: 'hidden',
  display: 'flex',
  alignItems: 'center',
  padding: '0 var(--space-2)',
  fontSize: 'var(--text-section-header)',
  fontWeight: 'var(--font-semibold)',
  minWidth: 0,
})

export const pooledSegFill = style({
  position: 'absolute',
  left: 0,
  top: 0,
  bottom: 0,
  backgroundColor: 'var(--primary)',
  opacity: 0.28,
})

export const pooledSegFillWarn = style({
  backgroundColor: 'var(--warning)',
  opacity: 0.35,
})

export const pooledSegFillDanger = style({
  backgroundColor: 'var(--danger)',
  opacity: 0.38,
})

export const pooledSegLabel = style([
  tabular,
  {
    position: 'relative',
    zIndex: 1,
    color: 'var(--foreground)',
  },
])

// Hero 2-column grid
export const heroGrid = style({
  'display': 'grid',
  'gridTemplateColumns': 'minmax(250px, 310px) minmax(0, 1fr)',
  'gap': 'var(--space-4)',
  'marginBottom': 'var(--space-4)',
  'alignItems': 'start',
  '@container': {
    [`${usageContainer} (max-width: 720px)`]: {
      gridTemplateColumns: 'minmax(0, 1fr)',
    },
  },
})

export const heroCard = style({
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  padding: 'var(--space-3)',
  minWidth: 0,
})

export const heroNumber = style([
  tabular,
  {
    fontSize: 'var(--text-3)',
    fontWeight: 'var(--font-semibold)',
    letterSpacing: '-0.025em',
    lineHeight: 1.15,
    margin: 'var(--space-1) 0 0',
    color: 'var(--foreground)',
  },
])

export const heroSub = style([
  tabular,
  {
    display: 'flex',
    alignItems: 'center',
    gap: 'var(--space-2)',
    flexWrap: 'wrap',
    fontSize: 'var(--text-8)',
    color: 'var(--muted-foreground)',
    margin: 'var(--space-1) 0 var(--space-3)',
  },
])

export const deltaPill = style([
  tabular,
  {
    fontSize: 'var(--text-section-header)',
    fontWeight: 'var(--font-semibold)',
    padding: '1px var(--space-2)',
    borderRadius: 'var(--radius-medium)',
    backgroundColor: 'var(--lm-success-subtle)',
    color: 'var(--success-text)',
  },
])

export const deltaPillUp = style({
  backgroundColor: 'var(--lm-warning-subtle)',
  color: 'var(--warning-text)',
})

export const honestNote = style({
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
  padding: 'var(--space-2)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-pill)',
  marginBottom: 'var(--space-3)',
})

export const providerRank = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  marginTop: 'var(--space-2)',
})

export const rankRow = style([
  controlReset,
  {
    display: 'grid',
    gridTemplateColumns: 'auto minmax(0, 1fr) auto',
    alignItems: 'center',
    gap: 'var(--space-2)',
    padding: 'var(--space-1) var(--space-2)',
    borderRadius: 'var(--radius-pill)',
    color: 'var(--foreground)',
    textAlign: 'left',
    cursor: 'pointer',
    minWidth: 0,
    selectors: {
      '&:hover': {
        backgroundColor: 'var(--secondary)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '1px',
      },
    },
  },
])

export const rankRowSelected = style({
  backgroundColor: 'var(--secondary)',
  fontWeight: 'var(--font-semibold)',
})

export const rankName = style({
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  display: 'block',
})

export const rankSub = style([
  tabular,
  {
    fontSize: 'var(--text-section-header)',
    color: 'var(--muted-foreground)',
    display: 'block',
  },
])

export const rankVal = style([
  tabular,
  {
    fontSize: 'var(--text-8)',
    fontWeight: 'var(--font-semibold)',
    textAlign: 'right',
    whiteSpace: 'nowrap',
  },
])

// Stacked chart panel
export const chartCard = style({
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  padding: 'var(--space-3)',
  minWidth: 0,
})

export const chartStage = style({
  position: 'relative',
  width: '100%',
  marginTop: 'var(--space-2)',
})

export const USAGE_CHART_HEIGHT_PX = 220

export const usageChartHost = style({
  width: '100%',
  height: `${USAGE_CHART_HEIGHT_PX}px`,
})

export const usageChartError = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-2)',
  height: `${USAGE_CHART_HEIGHT_PX}px`,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const usageTooltipCard = style([
  floatingCardSurface,
  {
    display: 'flex',
    flexDirection: 'column',
    gap: 'var(--space-1)',
    minWidth: '180px',
    maxWidth: '280px',
    fontSize: 'var(--text-section-header)',
    color: 'var(--foreground)',
    fontVariantNumeric: 'tabular-nums',
  },
])

export const usageTooltipHeader = style({
  display: 'flex',
  alignItems: 'baseline',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
})

export const usageTooltipMeta = style({
  color: 'var(--muted-foreground)',
  fontWeight: 'var(--font-medium)',
})

export const usageTooltipRows = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  paddingTop: 'var(--space-1)',
  borderTop: '1px solid var(--border)',
})

export const usageTooltipRow = style({
  display: 'grid',
  gridTemplateColumns: 'auto minmax(0, 1fr) auto',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const usageTooltipRowHidden = style({
  opacity: 0.45,
})

export const usageTooltipLabel = style({
  color: 'var(--muted-foreground)',
})

export const usageTooltipValue = style({
  color: 'var(--foreground)',
  fontWeight: 'var(--font-medium)',
  textAlign: 'right',
  whiteSpace: 'nowrap',
})

export const legendChips = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  marginTop: 'var(--space-2)',
})

export const legendChip = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    gap: 'var(--space-1)',
    fontSize: 'var(--text-section-header)',
    fontWeight: 'var(--font-medium)',
    color: 'var(--foreground)',
    backgroundColor: 'var(--background)',
    border: '1px solid var(--border)',
    borderRadius: 'var(--radius-medium)',
    padding: '3px var(--space-2)',
    cursor: 'pointer',
    selectors: {
      '&:hover': {
        backgroundColor: 'var(--faint)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '1px',
      },
    },
  },
])

export const legendChipOff = style({
  opacity: 0.42,
  textDecoration: 'line-through',
})

export const swatch = style({
  width: '8px',
  height: '8px',
  borderRadius: 'var(--radius-small)',
  display: 'inline-block',
  flexShrink: 0,
})

// 5-Metric Totals Strip
export const totalsStrip = style([
  tabular,
  {
    display: 'grid',
    gridTemplateColumns: 'repeat(auto-fit, minmax(145px, 1fr))',
    gap: 'var(--space-3)',
    padding: 'var(--space-3)',
    backgroundColor: 'var(--card)',
    border: '1px solid var(--border)',
    borderRadius: 'var(--radius-large)',
    marginBottom: 'var(--space-4)',
  },
])

export const metricCellLabel = style({
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
  marginBottom: '2px',
})

export const metricCellVal = style({
  fontSize: 'var(--text-5)',
  fontWeight: 'var(--font-semibold)',
  letterSpacing: '-0.01em',
  color: 'var(--foreground)',
})

export const metricCellSub = style({
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
})

// Breakdown & turns tables
export const tableWrap = style({
  overflowX: 'auto',
  minWidth: 0,
})

export const dataTable = style([
  tabular,
  {
    width: '100%',
    borderCollapse: 'collapse',
    fontSize: 'var(--text-8)',
  },
])

export const tableTh = style({
  textAlign: 'left',
  fontSize: 'var(--text-section-header)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--muted-foreground)',
  padding: 'var(--space-2)',
  borderBottom: '1px solid var(--border)',
  whiteSpace: 'nowrap',
})

export const tableThNum = style([
  tableTh,
  { textAlign: 'right' },
])

export const tableSortBtn = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    gap: 'var(--space-1)',
    cursor: 'pointer',
    color: 'inherit',
    font: 'inherit',
    selectors: {
      '&:hover': {
        color: 'var(--foreground)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '1px',
        borderRadius: 'var(--radius-small)',
      },
    },
  },
])

export const tableTd = style({
  padding: 'var(--space-2)',
  borderBottom: '1px solid var(--border)',
  verticalAlign: 'middle',
})

export const tableTdNum = style([
  tableTd,
  { textAlign: 'right', whiteSpace: 'nowrap' },
])

export const tableRow = style({
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--faint)',
    },
  },
})

export const shareBarBg = style({
  width: '60px',
  height: '6px',
  backgroundColor: 'var(--secondary)',
  borderRadius: 'var(--radius-full)',
  display: 'inline-block',
  verticalAlign: 'middle',
  marginRight: 'var(--space-2)',
  overflow: 'hidden',
})

export const shareBarFill = style({
  display: 'block',
  height: '100%',
  backgroundColor: 'var(--primary)',
  borderRadius: 'var(--radius-full)',
})

// Semantic badges / tags
export const tag = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '3px',
  fontSize: '10px',
  fontWeight: 'var(--font-semibold)',
  padding: '1px 6px',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--secondary)',
  color: 'var(--muted-foreground)',
  whiteSpace: 'nowrap',
  lineHeight: 1.5,
})

export const tagOk = style({
  backgroundColor: 'var(--lm-success-subtle)',
  color: 'var(--success-text)',
})

export const tagWarn = style({
  backgroundColor: 'var(--lm-warning-subtle)',
  color: 'var(--warning-text)',
})

export const tagPrimary = style({
  backgroundColor: 'var(--faint)',
  color: 'var(--primary)',
  border: '1px solid var(--border)',
})

export const inlineLinkBtn = style([
  controlReset,
  tag,
  {
    cursor: 'pointer',
    border: '1px solid var(--border)',
    backgroundColor: 'var(--background)',
    color: 'var(--foreground)',
    selectors: {
      '&:hover': {
        backgroundColor: 'var(--secondary)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '1px',
      },
    },
  },
])

// Heatmap
export const heatmapWrap = style({
  overflowX: 'auto',
  paddingTop: 'var(--space-1)',
})

export const heatmapGridRow = style({
  display: 'flex',
  alignItems: 'flex-start',
  flexWrap: 'wrap',
  gap: 'var(--space-4)',
})

export const heatmapLayout = style({
  display: 'inline-flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
})

export const heatmapWeekdays = style({
  display: 'grid',
  gridTemplateRows: 'repeat(7, 12px)',
  rowGap: '3px',
  alignItems: 'center',
  fontSize: '9px',
  lineHeight: 1,
  color: 'var(--muted-foreground)',
  userSelect: 'none',
})

export const heatmapGrid = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(8, 12px)',
  gridTemplateRows: 'repeat(7, 12px)',
  gridAutoFlow: 'column',
  gap: '3px',
})

export const heatmapCell = style([
  controlReset,
  {
    'width': '12px',
    'height': '12px',
    'borderRadius': 'var(--radius-small)',
    'boxSizing': 'border-box',
    'cursor': 'pointer',
    'transition': 'background-color var(--transition-fast)',
    '@media': {
      '(prefers-reduced-motion: reduce)': {
        transition: 'none',
      },
    },
    'selectors': {
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '1px',
      },
    },
  },
])

export const heatmapCellByState = styleVariants({
  'active': [heatmapCell, { backgroundColor: 'var(--primary)' }],
  'zero': [heatmapCell, { backgroundColor: 'var(--secondary)' }],
  'no-data': [
    heatmapCell,
    {
      backgroundColor: 'transparent',
      border: '1px solid var(--border)',
      backgroundImage: 'linear-gradient(135deg, transparent 45%, var(--muted-foreground) 45%, var(--muted-foreground) 55%, transparent 55%)',
    },
  ],
  'future': [
    heatmapCell,
    {
      backgroundColor: 'transparent',
      border: '1px dashed var(--border)',
    },
  ],
})

export const heatmapActiveTier = styleVariants({
  1: { backgroundColor: 'color-mix(in srgb, var(--primary) 30%, transparent)' },
  2: { backgroundColor: 'color-mix(in srgb, var(--primary) 55%, transparent)' },
  3: { backgroundColor: 'color-mix(in srgb, var(--primary) 78%, transparent)' },
  4: { backgroundColor: 'var(--primary)' },
})

export const heatmapStats = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
})

// Limits view cards
export const limitsGrid = style({
  'display': 'grid',
  'gridTemplateColumns': 'repeat(auto-fit, minmax(310px, 1fr))',
  'gap': 'var(--space-3)',
  'marginBottom': 'var(--space-4)',
  '@container': {
    [`${usageContainer} (max-width: 480px)`]: {
      gridTemplateColumns: 'minmax(0, 1fr)',
    },
  },
})

export const quotaCard = style({
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  padding: 'var(--space-3)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const quotaCardHead = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
})

export const quotaCardTitle = style({
  fontWeight: 'var(--font-semibold)',
  fontSize: 'var(--text-7)',
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const quotaFoot = style({
  marginTop: 'auto',
  paddingTop: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
})

// Burning Now & Retry Queue
export const burnList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const burnRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  padding: 'var(--space-2) var(--space-3)',
  backgroundColor: 'var(--background)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-pill)',
})

export const burnRowHot = style({
  backgroundColor: 'var(--lm-warning-subtle)',
  borderColor: 'var(--warning)',
})

export const burnLeft = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
  flex: '1 1 200px',
})

export const burnTitle = style({
  fontWeight: 'var(--font-semibold)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
})

export const burnMeta = style([
  tabular,
  {
    fontSize: 'var(--text-section-header)',
    color: 'var(--muted-foreground)',
    display: 'flex',
    alignItems: 'center',
    flexWrap: 'wrap',
    gap: 'var(--space-1)',
  },
])

export const burnActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexShrink: 0,
})

// Sessions pane
export const sessionsToolbar = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  marginBottom: 'var(--space-3)',
})

export const searchInputWrap = style({
  position: 'relative',
  display: 'inline-flex',
  alignItems: 'center',
  minWidth: '200px',
  flex: '0 1 300px',
})

export const searchInput = style({
  width: '100%',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  padding: 'var(--space-1) var(--space-2) var(--space-1) var(--space-6)',
  selectors: {
    '&:focus-visible': {
      outline: 'none',
      borderColor: 'var(--ring)',
    },
  },
})

export const searchIcon = style({
  position: 'absolute',
  left: 'var(--space-2)',
  color: 'var(--muted-foreground)',
  pointerEvents: 'none',
})

export const sessionCard = style({
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  marginBottom: 'var(--space-2)',
  overflow: 'hidden',
})

export const sessionSummaryBtn = style([
  controlReset,
  tabular,
  {
    'boxSizing': 'border-box',
    'width': '100%',
    'display': 'grid',
    'gridTemplateColumns': 'auto minmax(0, 1.8fr) 110px 84px 86px minmax(88px, auto)',
    'gap': 'var(--space-2)',
    'alignItems': 'center',
    'padding': 'var(--space-2) var(--space-3)',
    'fontSize': 'var(--text-8)',
    'color': 'var(--foreground)',
    'textAlign': 'left',
    'cursor': 'pointer',
    'selectors': {
      '&:hover': {
        backgroundColor: 'var(--faint)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
    },
    '@container': {
      [`${usageContainer} (max-width: 560px)`]: {
        gridTemplateColumns: 'auto minmax(0, 1fr) auto',
      },
    },
  },
])

export const hideNarrow = style({
  '@container': {
    [`${usageContainer} (max-width: 560px)`]: {
      display: 'none',
    },
  },
})

export const sessionTitleLine = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexWrap: 'wrap',
  minWidth: 0,
})

export const sessionSubLine = style({
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
  display: 'block',
  marginTop: '2px',
})

export const sessionTurnsWrap = style({
  padding: 'var(--space-2) var(--space-3) var(--space-3)',
  borderTop: '1px solid var(--border)',
  backgroundColor: 'var(--faint)',
})

export const childTurnIndent = style({
  paddingLeft: 'var(--space-4)',
  color: 'var(--muted-foreground)',
})

// Price Override Dialog form
export const dialogForm = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

export const dialogField = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})

export const dialogLabel = style({
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--foreground)',
})

export const dialogHint = style({
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
})

export const dialogGrid = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(auto-fit, minmax(150px, 1fr))',
  gap: 'var(--space-2)',
})

export const priceListRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
})

export const dialogFooter = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  paddingTop: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
})

export const dialogFooterRight = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  marginLeft: 'auto',
})

export const emptyPane = style({
  padding: 'var(--space-5)',
  textAlign: 'center',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
})

export const loadMoreWrap = style({
  display: 'flex',
  justifyContent: 'center',
  marginTop: 'var(--space-3)',
})
