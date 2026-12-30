import { createContainer, style } from '@vanilla-extract/css'

/**
 * The box whose width the tabs follow. A caller in a sidebar gives this name to the box around the
 * bar. The bar cannot be the container itself: a popover takes its width from its content, and a
 * container has none to give.
 */
export const filterTabBarHost = createContainer()

/** Up to this width, the five filters of the Files section need the compact size. */
const COMPACT_BAR_PX = 300

// A row of filter tabs above the region they swap. Sized for a sidebar section
// header and for a popover card alike: the type is the small one, and the rule
// under it is the boundary against the panel.
export const tabBar = style({
  display: 'flex',
  alignItems: 'center',
  gap: '1px',
  padding: '3px var(--overlay-inset)',
  borderBottom: '1px solid var(--border)',
  borderRadius: 0,
  flexShrink: 0,
  fontSize: 'var(--text-8)',
  backgroundColor: 'inherit',
  // Tabs are nowrap; a long set in a sidebar that the user made very narrow must
  // scroll inside the bar instead of widening the parent.
  overflowX: 'auto',
  minWidth: 0,
  width: '100%',
})

export const tabButton = style({
  'all': 'unset',
  'boxSizing': 'border-box',
  'display': 'inline-flex',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'cursor': 'pointer',
  'padding': '2px var(--space-2)',
  'borderRadius': 'var(--radius-pill)',
  'color': 'var(--muted-foreground)',
  'transition': 'color 0.1s, background-color 0.1s',
  'whiteSpace': 'nowrap',
  'selectors': {
    '&:hover': {
      color: 'var(--foreground)',
    },
    // `all: unset` above drops the UA focus ring with everything else, and this
    // is a roving tabindex: selection MOVES focus between the tabs, so without a
    // ring the keyboard user cannot see where they are.
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
  },
  '@container': {
    [`${filterTabBarHost} (max-width: ${COMPACT_BAR_PX}px)`]: {
      paddingInline: '4px',
      fontSize: 'var(--text-section-header)',
    },
  },
})

export const tabCount = style({
  fontSize: 'var(--text-section-header)',
  color: 'var(--muted-foreground)',
  fontWeight: 'var(--font-semibold)',
  fontVariantNumeric: 'tabular-nums',
})

export const tabButtonActive = style({
  color: 'var(--foreground)',
  backgroundColor: 'var(--sidebar-selected)',
})
