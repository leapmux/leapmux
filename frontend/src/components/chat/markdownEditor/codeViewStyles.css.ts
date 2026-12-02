import { style } from '@vanilla-extract/css'
import {
  pierreHostContainerBase,
  pierreHostVars,
  plainCodeContentCellRule,
  plainCodeGutterCellRule,
} from '../pierrePlainStyles.css'
import { codeSurface } from '../syntaxTokenColors.css'

// Code view container (used by ReadResultView for single-file source display).
// Sets inherited Pierre CSS custom properties for Shadow DOM `<diffs-container>`
// and anchors off-flow pre-paint hosts while PlainReadBody holds the exact layout.
export const codeViewContainer = style({
  ...pierreHostContainerBase,
  vars: {
    ...pierreHostVars,
  },
})

export const codeViewLineNumber = style(plainCodeGutterCellRule)

export const codeViewContent = style(plainCodeContentCellRule)

export const codeViewElision = style({
  color: 'var(--code-muted-foreground)',
  fontStyle: 'italic',
})

// Shadow DOM host: paints the syntax surface palette; Pierre owns token styles
// inside `<diffs-container>.shadowRoot`.
codeSurface(codeViewContainer, 'page', [])
