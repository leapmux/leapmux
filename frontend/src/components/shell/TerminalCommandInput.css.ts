import { globalStyle, keyframes, style } from '@vanilla-extract/css'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { breakpoints } from '~/styles/tokens'

/**
 * Typography and wrapping metrics shared by the `<textarea>` and its syntax
 * highlight `<pre>` underlay. Keeping them in one object guarantees the caret
 * and highlighted glyphs align across desktop and mobile viewports.
 */
const sharedTextMetrics = {
  'gridArea': '1 / 1',
  'width': '100%',
  'minWidth': 0,
  'margin': 0,
  'padding': 0,
  'border': 'none',
  'fontFamily': 'var(--font-mono)',
  'fontSize': 'var(--text-7)',
  'fontWeight': 400,
  'fontStyle': 'normal',
  'letterSpacing': 'normal',
  'lineHeight': 'var(--leading-normal)',
  'tabSize': 2,
  'whiteSpace': 'pre-wrap' as const,
  'overflowWrap': 'break-word' as const,
  'wordBreak': 'normal' as const,
  'minHeight': 'calc(3 * var(--text-7) * var(--leading-normal))',
  // Both layers scroll at the same height, so the box states it once.
  'maxHeight': 'var(--term-cmd-max-height)',
  'overflowY': 'auto' as const,
  'overflowX': 'hidden' as const,
  'boxSizing': 'border-box' as const,
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      // Prevents iOS Safari auto-zoom on focus; mirrored on both layers so
      // caret geometry never diverges from the highlighted text on mobile.
      fontSize: '16px',
      minHeight: 'calc(3 * 16px * var(--leading-normal))',
    },
  },
}

// Two identical blink keyframes per cursor form let keystrokes flip between
// them and restart the blink cycle from solid ON without a forced layout reflow.
const cursorCharBlinkA = keyframes({
  '0%, 49.9%': {
    backgroundColor: 'var(--term-cmd-cursor)',
    color: 'var(--term-cmd-bg)',
  },
  '50%, 100%': {
    backgroundColor: 'transparent',
  },
})

const cursorCharBlinkB = keyframes({
  '0%, 49.9%': {
    backgroundColor: 'var(--term-cmd-cursor)',
    color: 'var(--term-cmd-bg)',
  },
  '50%, 100%': {
    backgroundColor: 'transparent',
  },
})

const cursorEolBlinkA = keyframes({
  '0%, 49.9%': {
    opacity: 1,
  },
  '50%, 100%': {
    opacity: 0,
  },
})

const cursorEolBlinkB = keyframes({
  '0%, 49.9%': {
    opacity: 1,
  },
  '50%, 100%': {
    opacity: 0,
  },
})

const CURSOR_BLINK_DURATION = '1.06s'

/** Terminal-themed container for the initial-command input on the Terminal draft tab. */
export const box = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  backgroundColor: 'var(--term-cmd-bg)',
  color: 'var(--term-cmd-fg)',
  border: '1px solid var(--input)',
  borderRadius: 'var(--radius-large)',
  cursor: 'text',
  transition: 'border-color var(--transition-fast), box-shadow var(--transition-fast)',
  selectors: {
    '&[data-theme="dark"]': {
      colorScheme: 'dark',
    },
    '&[data-theme="light"]': {
      colorScheme: 'light',
    },
    '&[data-disabled="true"]': {
      opacity: 0.65,
      cursor: 'default',
    },
    '&:has([aria-invalid="true"])': {
      borderColor: 'var(--danger)',
    },
    '&:focus-within': {
      borderColor: 'var(--ring)',
      boxShadow: `0 0 0 ${DESIGN_TOKENS.focus.inputHaloWidthPx}px rgb(from var(--ring) r g b / ${DESIGN_TOKENS.focus.inputHaloAlpha})`,
    },
  },
})

export const prompt = style({
  'flexShrink': 0,
  'fontFamily': 'var(--font-mono)',
  'fontSize': 'var(--text-7)',
  'lineHeight': 'var(--leading-normal)',
  'color': 'color-mix(in srgb, var(--term-cmd-fg) 56%, transparent)',
  'userSelect': 'none',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      fontSize: '16px',
    },
  },
})

export const editorStack = style({
  display: 'grid',
  flex: '1 1 auto',
  minWidth: 0,
  position: 'relative',
})

export const highlightLayer = style({
  ...sharedTextMetrics,
  color: 'var(--term-cmd-fg)',
  pointerEvents: 'none',
  userSelect: 'none',
  background: 'transparent',
})

export const placeholder = style({
  color: 'color-mix(in srgb, var(--term-cmd-fg) 48%, transparent)',
  paddingInlineStart: 'calc(1ch + 0.35em)',
})

export const placeholderNoCursor = style({
  color: 'color-mix(in srgb, var(--term-cmd-fg) 48%, transparent)',
})

/** Character covered by the xterm-style block cursor (inverted when focused). */
export const cursorChar = style({
  display: 'inline',
  borderRadius: 'var(--radius-small)',
})

export const cursorCharInactive = style({
  boxShadow: 'inset 0 0 0 1px var(--term-cmd-cursor)',
})

export const cursorCharBlinkPhaseA = style({
  'backgroundColor': 'var(--term-cmd-cursor)',
  'animation': `${cursorCharBlinkA} ${CURSOR_BLINK_DURATION} step-end infinite`,
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      animation: 'none',
    },
  },
})

export const cursorCharBlinkPhaseB = style({
  'backgroundColor': 'var(--term-cmd-cursor)',
  'animation': `${cursorCharBlinkB} ${CURSOR_BLINK_DURATION} step-end infinite`,
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      animation: 'none',
    },
  },
})

/** Zero-width inline anchor painting a 1ch xterm-style block cursor at EOL/EOF. */
export const cursorEol = style({
  position: 'relative',
  display: 'inline',
  selectors: {
    '&::after': {
      content: '""',
      position: 'absolute',
      left: 0,
      top: 0,
      bottom: 0,
      width: '1ch',
      borderRadius: 'var(--radius-small)',
      pointerEvents: 'none',
    },
  },
})

export const cursorEolInactive = style({
  selectors: {
    '&::after': {
      backgroundColor: 'transparent',
      boxShadow: 'inset 0 0 0 1px var(--term-cmd-cursor)',
    },
  },
})

export const cursorEolBlinkPhaseA = style({
  'selectors': {
    '&::after': {
      backgroundColor: 'var(--term-cmd-cursor)',
      animation: `${cursorEolBlinkA} ${CURSOR_BLINK_DURATION} step-end infinite`,
    },
  },
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      selectors: {
        '&::after': {
          animation: 'none',
        },
      },
    },
  },
})

export const cursorEolBlinkPhaseB = style({
  'selectors': {
    '&::after': {
      backgroundColor: 'var(--term-cmd-cursor)',
      animation: `${cursorEolBlinkB} ${CURSOR_BLINK_DURATION} step-end infinite`,
    },
  },
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      selectors: {
        '&::after': {
          animation: 'none',
        },
      },
    },
  },
})

export const textarea = style({
  ...sharedTextMetrics,
  position: 'relative',
  zIndex: 1,
  height: '100%',
  background: 'transparent',
  color: 'transparent',
  WebkitTextFillColor: 'transparent',
  caretColor: 'transparent',
  resize: 'none',
  outline: 'none',
  selectors: {
    // Keep the native placeholder attribute accessible while the underlay
    // paints the visible placeholder beside the block cursor without overlap.
    '&::placeholder': {
      color: 'transparent',
      WebkitTextFillColor: 'transparent',
    },
    '&[data-native-caret="true"]': {
      caretColor: 'var(--term-cmd-cursor)',
    },
    '&::selection': {
      backgroundColor: 'var(--term-cmd-selection)',
      color: 'var(--term-cmd-selection-fg)',
      WebkitTextFillColor: 'var(--term-cmd-selection-fg)',
    },
    '&:focus, &:focus-visible': {
      outline: 'none',
      boxShadow: 'none',
    },
  },
})

// Syntax tokens follow the terminal container's own `data-theme`, never the app
// UI polarity on `<html>`, so a dark terminal in a light UI highlights cleanly.
globalStyle(`${highlightLayer} span[data-syntax-token]`, {
  color: 'var(--hls-light, var(--term-cmd-fg))',
  fontStyle: 'var(--hls-light-font-style, inherit)',
  fontWeight: 'var(--hls-light-font-weight, inherit)',
  textDecoration: 'var(--hls-light-text-decoration, inherit)',
})

globalStyle(`${box}[data-theme="dark"] ${highlightLayer} span[data-syntax-token]`, {
  color: 'var(--hls-dark, var(--term-cmd-fg))',
  fontStyle: 'var(--hls-dark-font-style, inherit)',
  fontWeight: 'var(--hls-dark-font-weight, inherit)',
  textDecoration: 'var(--hls-dark-text-decoration, inherit)',
})

// Keep the inverted glyph color readable on reduced-motion systems where the
// keyframe animation does not override syntax token color.
globalStyle(`${box}[data-theme] ${highlightLayer} span.${cursorCharBlinkPhaseA}, ${box}[data-theme] ${highlightLayer} span.${cursorCharBlinkPhaseB}`, {
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      color: 'var(--term-cmd-bg)',
    },
  },
})
