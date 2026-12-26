import { keyframes, style } from '@vanilla-extract/css'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { floatingCardSurface, touchScrollContain } from '~/styles/popover.css'
import { clippedText, controlReset, overlineProperties } from '~/styles/shared.css'
import { CHAT_PAD_RIGHT_VAR, CHAT_RAIL_WIDTH_VAR } from '../chatChromeVars'
import {
  TOC_COARSE_ROW_HEIGHT_PX,
  TOC_INDENT_STEP_PX,
  TOC_PANEL_WIDTH_PX,
  TOC_ROW_GAP_PX,
  TOC_ROW_HEIGHT_PX,
} from './tocModel'

/**
 * Right inset for full-width chat rows (`assistant-text`, `ThinkingMessage`,
 * `MarkdownPlanLayout`, `CollapsibleContent`) so the floating ToC clears
 * `ChatScrollRail` while resolving to `0px` inside `ControlRequestBanner` where
 * `--chat-rail-width` is unset.
 */
export const CHAT_ROW_TOC_RIGHT_OFFSET = `max(0px, calc(var(${CHAT_RAIL_WIDTH_VAR}, var(${CHAT_PAD_RIGHT_VAR}, 0px)) - var(${CHAT_PAD_RIGHT_VAR}, 0px)))`

/**
 * Right inset for `bubbleFlushRight` rows (`UserContentMessage`,
 * `PlanExecutionMessage`) whose right padding is `var(--space-4)`.
 */
export const FLUSH_BUBBLE_TOC_RIGHT_OFFSET = `max(0px, calc(var(${CHAT_RAIL_WIDTH_VAR}, var(--space-4)) - var(--space-4)))`

/**
 * Right inset for `ArtifactInline` inside `artifactCardBody` + `1px` border +
 * `messageRow` padding.
 */
export const INLINE_ARTIFACT_TOC_RIGHT_OFFSET = `max(0px, calc(var(${CHAT_RAIL_WIDTH_VAR}, 0px) - var(${CHAT_PAD_RIGHT_VAR}, 0px) - var(--space-3) - 1px))`

const panelEnter = keyframes({
  from: {
    opacity: 0,
    transform: 'translateY(-4px)',
  },
  to: {
    opacity: 1,
    transform: 'translateY(0)',
  },
})

export const tocHost = style({
  position: 'relative',
  minWidth: 0,
})

export const clampedOverlay = style({
  position: 'absolute',
  inset: 0,
  pointerEvents: 'none',
  zIndex: 4,
})

export const pinnedAnchor = style({
  vars: {
    '--toc-right-offset': '0px',
  },
  position: 'absolute',
  zIndex: 5,
  pointerEvents: 'auto',
  right: 'var(--toc-right-offset, 0px)',
  maxWidth: 'calc(100% - var(--toc-right-offset, 0px) - var(--space-3))',
})

export const clampedAnchor = style({
  vars: {
    '--toc-right-offset': '0px',
  },
  position: 'absolute',
  top: 0,
  pointerEvents: 'auto',
  willChange: 'transform',
  right: 'var(--toc-right-offset, 0px)',
  maxWidth: 'calc(100% - var(--toc-right-offset, 0px) - var(--space-3))',
})

export const panel = style([
  floatingCardSurface,
  {
    'width': `${TOC_PANEL_WIDTH_PX}px`,
    'maxWidth': '100%',
    'display': 'flex',
    'flexDirection': 'column',
    'gap': '6px',
    'boxSizing': 'border-box',
    'overflow': 'hidden',
    '@media': {
      '(prefers-reduced-motion: no-preference)': {
        animation: `${panelEnter} ${DESIGN_TOKENS.motion.overlayMs}ms ${DESIGN_TOKENS.motion.easingFast}`,
      },
    },
  },
])

export const header = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexShrink: 0,
})

export const headerHeading = style({
  display: 'flex',
  alignItems: 'baseline',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const title = style({
  ...overlineProperties,
})

export const count = style({
  flexShrink: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
})

export const list = style([
  touchScrollContain,
  {
    flex: '1 1 auto',
    minHeight: 0,
    overflowY: 'auto',
    display: 'flex',
    flexDirection: 'column',
    gap: `${TOC_ROW_GAP_PX}px`,
    listStyle: 'none',
    margin: '0 -7px',
    padding: 0,
  },
])

export const listItem = style({
  margin: 0,
  padding: 0,
  minWidth: 0,
})

export const itemButton = style([
  controlReset,
  {
    'vars': {
      '--toc-depth': '0',
    },
    'width': '100%',
    'minWidth': 0,
    'boxSizing': 'border-box',
    'minHeight': `${TOC_ROW_HEIGHT_PX}px`,
    'paddingBlock': '3px',
    'paddingRight': '7px',
    'paddingLeft': `calc(7px + var(--toc-depth, 0) * ${TOC_INDENT_STEP_PX}px)`,
    'borderRadius': 'var(--radius-pill)',
    'fontFamily': 'inherit',
    'fontSize': 'var(--text-chrome)',
    'letterSpacing': 'var(--tracking-chrome)',
    'fontWeight': 'var(--font-normal)',
    'lineHeight': 1.3,
    'color': 'var(--foreground)',
    'textAlign': 'left',
    'display': 'flex',
    'alignItems': 'center',
    'cursor': 'pointer',
    'selectors': {
      '&:hover': {
        backgroundImage: 'linear-gradient(var(--hover-veil), var(--hover-veil))',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
    },
    '@media': {
      '(pointer: coarse)': {
        minHeight: `${TOC_COARSE_ROW_HEIGHT_PX}px`,
      },
    },
  },
])

export const itemButtonActive = style({
  backgroundColor: 'var(--accent)',
  color: 'var(--accent-foreground)',
  fontWeight: 'var(--font-medium)',
})

// Case 4 in ~/styles/shared.css.ts: label sits inside an interactive `<button>`
// wrapped in `<Tooltip showWhen="clipped">` so hover and keyboard focus on the
// button reveal truncated heading labels.
export const itemLabel = style([
  clippedText,
  {
    flex: '1 1 auto',
  },
])

export const minimizedButton = style([
  controlReset,
  {
    'width': '28px',
    'height': '28px',
    'boxSizing': 'border-box',
    'display': 'inline-flex',
    'alignItems': 'center',
    'justifyContent': 'center',
    'borderRadius': 'var(--radius-large)',
    'backgroundColor': 'var(--overlay-surface)',
    // `-webkit-backdrop-filter` must precede `backdrop-filter`: LightningCSS
    // drops the unprefixed declaration when the prefixed one comes last.
    'WebkitBackdropFilter': 'var(--overlay-backdrop)',
    'backdropFilter': 'var(--overlay-backdrop)',
    'border': '1px solid var(--overlay-border)',
    'boxShadow': 'var(--overlay-shadow)',
    'color': 'var(--muted-foreground)',
    'cursor': 'pointer',
    'selectors': {
      '&:hover': {
        backgroundImage: 'linear-gradient(var(--hover-veil), var(--hover-veil))',
        color: 'var(--foreground)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
    },
    '@media': {
      '(pointer: coarse)': {
        width: '36px',
        height: '36px',
      },
    },
  },
])
