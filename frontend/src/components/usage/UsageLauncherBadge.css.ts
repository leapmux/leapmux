import { style } from '@vanilla-extract/css'

// Modifiers on Oat `.badge.compact` for Agent Launcher headroom indicators.
export const launcherBadge = style({
  fontVariantNumeric: 'tabular-nums',
})

export const launcherBadgeStale = style({
  opacity: 0.72,
})
