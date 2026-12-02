import { style } from '@vanilla-extract/css'
import { codeTypography } from '~/styles/codeBlock'
import {
  codeSurface,
  pierreHostVars,
  plainCodeContent,
  plainCodeLine,
  plainCodeLineNumber,
} from '../syntaxTokenColors.css'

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
    ...pierreHostVars,
  },
})

export const codeViewLine = style(plainCodeLine)

export const codeViewLineNumber = style({
  ...plainCodeLineNumber,
  color: 'var(--faint-foreground)',
})

export const codeViewContent = style(plainCodeContent)

// Shadow DOM host: paints the syntax surface palette; Pierre owns token styles
// inside `<diffs-container>.shadowRoot`.
codeSurface(codeViewContainer, 'page', [])
