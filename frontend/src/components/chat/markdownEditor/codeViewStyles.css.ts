import { style } from '@vanilla-extract/css'
import { codeTypography } from '~/styles/codeBlock'
import {
  codeSurface,
  pierreHostVars,
  pierrePrePaintHost,
  plainCodeContentCell,
  plainCodeExpandLine,
  plainCodeGrid,
  plainCodeGutterCell,
  plainCodeGutterNumber,
  plainCodeRow,
} from '../syntaxTokenColors.css'

// Code view container (used by ReadResultView for single-file source display).
// Sets inherited Pierre CSS custom properties for Shadow DOM `<diffs-container>`
// and anchors off-flow pre-paint hosts while PlainReadBody holds the exact layout.
export const codeViewContainer = style({
  ...codeTypography,
  position: 'relative',
  overflow: 'auto',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  marginTop: 'var(--space-1)',
  vars: {
    ...pierreHostVars,
  },
})

export const codeViewPlainGrid = style(plainCodeGrid)

export const codeViewLine = style(plainCodeRow)

export const codeViewLineNumber = style(plainCodeGutterCell)

export const codeViewLineNumberContent = style(plainCodeGutterNumber)

export const codeViewContent = style(plainCodeContentCell)

export const codeViewElision = style({
  color: 'var(--code-muted-foreground)',
  fontStyle: 'italic',
})

export const codeViewExpandLine = style(plainCodeExpandLine)

export const codeViewPrePaintHost = style(pierrePrePaintHost)

// Shadow DOM host: paints the syntax surface palette; Pierre owns token styles
// inside `<diffs-container>.shadowRoot`.
codeSurface(codeViewContainer, 'page', [])
