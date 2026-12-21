import { style } from '@vanilla-extract/css'
import { floatingCardSurface } from '~/styles/popover.css'
import { controlReset, overlineProperties } from '~/styles/shared.css'

export const footerContainer = 'usage-sidebar-footer'

export const footerRoot = style({
  containerType: 'inline-size',
  containerName: footerContainer,
  width: '100%',
  minWidth: 0,
  padding: 'var(--space-2) 0',
})

export const footerRootSection = style({
  containerType: 'inline-size',
  containerName: footerContainer,
  boxSizing: 'border-box',
  width: '100%',
  minWidth: 0,
  padding: 'var(--space-1) var(--space-2) var(--space-2)',
})

export const stripButton = style([
  controlReset,
  {
    boxSizing: 'border-box',
    width: '100%',
    minWidth: 0,
    display: 'flex',
    flexDirection: 'column',
    gap: 'var(--space-1)',
    padding: 'var(--space-2)',
    backgroundColor: 'var(--card)',
    border: '1px solid var(--border)',
    borderRadius: 'var(--radius-pill)',
    color: 'var(--foreground)',
    textAlign: 'left',
    cursor: 'pointer',
    transition: 'background-color var(--transition-fast), border-color var(--transition-fast)',
    selectors: {
      '&:hover': {
        backgroundColor: 'var(--sidebar-hover)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '1px',
      },
    },
  },
])

export const stripButtonSection = style([
  stripButton,
  {
    padding: 'var(--space-1) var(--space-2)',
    backgroundColor: 'transparent',
    border: 'none',
    borderRadius: 'var(--radius-medium)',
  },
])

export const stripHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const stripHeading = style({
  fontSize: 'var(--text-section-header)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
  lineHeight: 1.2,
})

export const stripHeaderMeta = style({
  fontSize: '10px',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
})

export const stripLines = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const stripLine = style({
  'display': 'grid',
  'gridTemplateColumns': 'minmax(44px, 60px) 24px minmax(0, 1fr) 32px',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'fontSize': 'var(--text-section-header)',
  'fontVariantNumeric': 'tabular-nums',
  'lineHeight': 1.25,
  'minWidth': 0,
  '@container': {
    [`${footerContainer} (max-width: 190px)`]: {
      gridTemplateColumns: 'minmax(38px, 54px) minmax(0, 1fr) 30px',
    },
  },
})

export const stripLineExtraNarrow = style({
  '@container': {
    [`${footerContainer} (max-width: 170px)`]: {
      display: 'none',
    },
  },
})

export const stripProvider = style({
  color: 'var(--foreground)',
  fontWeight: 'var(--font-medium)',
})

export const stripWindow = style({
  'color': 'var(--muted-foreground)',
  'whiteSpace': 'nowrap',
  '@container': {
    [`${footerContainer} (max-width: 190px)`]: {
      display: 'none',
    },
  },
})

export const stripPct = style({
  textAlign: 'right',
  fontWeight: 'var(--font-semibold)',
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--foreground)',
})

export const stripPctWarn = style({
  color: 'var(--warning-text)',
})

export const stripPctDanger = style({
  color: 'var(--danger-text)',
})

export const stripPctStale = style({
  color: 'var(--muted-foreground)',
})

export const stripUrgency = style({
  display: 'block',
  fontSize: '10px',
  lineHeight: 1.3,
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
  marginTop: '2px',
})

export const stripUrgencyWarn = style({
  color: 'var(--warning-text)',
  fontWeight: 'var(--font-medium)',
})

export const stripUrgencyDanger = style({
  color: 'var(--danger-text)',
  fontWeight: 'var(--font-medium)',
})

export const stripMoreCount = style({
  fontSize: '10px',
  fontWeight: 'var(--font-semibold)',
  fontVariantNumeric: 'tabular-nums',
  padding: '0 var(--space-1)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--secondary)',
  color: 'var(--muted-foreground)',
})

export const stripEmpty = style({
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
  lineHeight: 1.3,
})

// Collapsed 45px sidebar rail pill trigger
export const railTrigger = style([
  controlReset,
  {
    boxSizing: 'border-box',
    display: 'flex',
    flexDirection: 'column',
    alignItems: 'center',
    justifyContent: 'center',
    gap: '2px',
    width: '36px',
    minHeight: '36px',
    padding: 'var(--space-1) 2px',
    borderRadius: 'var(--radius-pill)',
    border: '1px solid var(--border)',
    backgroundColor: 'var(--background)',
    color: 'var(--foreground)',
    cursor: 'pointer',
    fontVariantNumeric: 'tabular-nums',
    transition: 'background-color var(--transition-fast), border-color var(--transition-fast)',
    selectors: {
      '&:hover': {
        backgroundColor: 'var(--sidebar-hover)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '1px',
      },
    },
  },
])

export const railTriggerWarn = style({
  backgroundColor: 'var(--lm-warning-subtle)',
  borderColor: 'var(--warning)',
  color: 'var(--warning-text)',
})

export const railTriggerDanger = style({
  backgroundColor: 'var(--lm-danger-subtle)',
  borderColor: 'var(--danger)',
  color: 'var(--danger-text)',
})

export const railTriggerPct = style({
  fontSize: '10px',
  fontWeight: 'var(--font-semibold)',
  lineHeight: 1,
  fontVariantNumeric: 'tabular-nums',
})

// Frosted Usage Quick Popover (floating overlay surface; never set unconditional display)
export const popoverSurface = style([
  floatingCardSurface,
  {
    width: 'min(420px, calc(100vw - var(--space-4) * 2))',
    maxHeight: 'min(72vh, 560px)',
    gap: 'var(--space-2)',
    color: 'var(--foreground)',
  },
])

export const popoverHead = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  paddingBottom: 'var(--space-2)',
  borderBottom: '1px solid var(--border)',
})

export const popoverTitleGroup = style({
  display: 'flex',
  alignItems: 'baseline',
  flexWrap: 'wrap',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const popoverTitle = style({
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
})

export const popoverMeta = style({
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
})

export const popoverHeadRight = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const popoverBody = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  overflowY: 'auto',
  minHeight: 0,
})

export const popoverSection = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const popoverSectionTitle = style({
  ...overlineProperties,
  margin: 0,
})

export const popoverQuotaList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const popoverQuotaItem = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})

export const popoverQuotaMeta = style({
  display: 'flex',
  alignItems: 'baseline',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-8)',
})

export const popoverQuotaName = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--foreground)',
  flex: '1 1 auto',
  minWidth: 0,
})

export const popoverQuotaValue = style({
  fontVariantNumeric: 'tabular-nums',
  fontWeight: 'var(--font-semibold)',
  whiteSpace: 'nowrap',
  color: 'var(--foreground)',
})

export const popoverQuotaSub = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
})

export const popoverTag = style({
  display: 'inline-block',
  flexShrink: 0,
  fontSize: '10px',
  fontWeight: 'var(--font-semibold)',
  padding: '1px 5px',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--secondary)',
  color: 'var(--muted-foreground)',
  whiteSpace: 'nowrap',
})

export const popoverTagWarn = style({
  backgroundColor: 'var(--lm-warning-subtle)',
  color: 'var(--warning-text)',
})

export const popoverBalances = style({
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
  paddingTop: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
  lineHeight: 1.4,
})

export const popoverOpList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})

export const popoverOpRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-pill)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
  fontSize: 'var(--text-section-header)',
})

export const popoverOpInfo = style({
  display: 'flex',
  flexDirection: 'column',
  minWidth: 0,
  flex: 1,
  gap: '1px',
})

export const popoverOpTitle = style({
  display: 'block',
  fontWeight: 'var(--font-medium)',
  color: 'var(--foreground)',
})

export const popoverOpSub = style({
  display: 'block',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
})

export const popoverOpFocusBtn = style({
  fontSize: 'var(--text-section-header)',
  padding: '2px var(--space-2)',
  flexShrink: 0,
})

export const popoverOfflineBox = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  padding: 'var(--space-2)',
  borderRadius: 'var(--radius-pill)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
})

export const popoverFoot = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  paddingTop: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
})

export const openTabBtn = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  padding: 'var(--space-1) var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--primary)',
  backgroundColor: 'var(--background)',
  color: 'var(--primary)',
  cursor: 'pointer',
  whiteSpace: 'nowrap',
  transition: 'background-color var(--transition-fast), border-color var(--transition-fast)',
  selectors: {
    '&:hover:not(:disabled)': {
      backgroundColor: 'var(--primary-subtle)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
    '&:disabled': {
      opacity: 0.5,
      cursor: 'not-allowed',
      borderColor: 'var(--border)',
      color: 'var(--muted-foreground)',
    },
  },
})
