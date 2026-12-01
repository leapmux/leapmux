import { style } from '@vanilla-extract/css'
import { codeTypography, codeWrap } from '~/styles/codeBlock'
import { codeSurface } from '../syntaxTokenColors.css'

// Code view container (used by ReadResultView for single-file source display).
// Sets inherited Pierre CSS custom properties for Shadow DOM `<diffs-container>`
// and preserves the plain/premeasure light-DOM row classes below.
export const codeViewContainer = style({
  ...codeTypography,
  overflow: 'auto',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  marginTop: 'var(--space-1)',
  vars: {
    '--diffs-font-family': 'var(--font-mono)',
    '--diffs-header-font-family': 'var(--font-sans)',
    '--diffs-font-size': 'var(--text-8)',
    '--diffs-line-height': '1.5',
    '--diffs-fg-number-override': 'var(--code-muted-foreground)',
  },
})

export const codeViewLine = style({
  ...codeWrap,
  display: 'flex',
  padding: '0 var(--space-2)',
})

export const codeViewLineNumber = style({
  display: 'inline-block',
  flexShrink: 0,
  userSelect: 'none',
  textAlign: 'right',
  color: 'var(--faint-foreground)',
  whiteSpace: 'nowrap',
  marginRight: 'var(--space-2)',
})

export const codeViewContent = style({
  flex: 1,
  minWidth: 0,
})

// Shadow DOM host: paints the syntax surface palette; Pierre owns token styles
// inside `<diffs-container>.shadowRoot`.
codeSurface(codeViewContainer, 'page', [])
