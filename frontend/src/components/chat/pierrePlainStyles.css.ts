import type { StyleRule } from '@vanilla-extract/css'
import { style } from '@vanilla-extract/css'
import { PIERRE_TAB_SIZE } from '~/lib/pierreConstants'
import { codeTypography } from '~/styles/codeBlock'

/** Shared inherited Pierre Shadow DOM custom properties for code and diff hosts. */
export const pierreHostVars = {
  '--diffs-font-family': codeTypography.fontFamily,
  '--diffs-header-font-family': 'var(--font-sans)',
  '--diffs-font-size': codeTypography.fontSize,
  '--diffs-line-height': String(codeTypography.lineHeight),
  '--diffs-tab-size': String(PIERRE_TAB_SIZE),
  '--diffs-gap-block': 'var(--space-2)',
  '--diffs-gap-inline': 'var(--space-2)',
  '--diffs-fg-number-override': 'var(--code-muted-foreground)',
} as const

/** Shared outer container geometry for Pierre code and diff host panels. */
export const pierreHostContainerBase: StyleRule = {
  ...codeTypography,
  position: 'relative',
  overflow: 'auto',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  marginTop: 'var(--space-1)',
}

/**
 * Shared plain/premeasure light-DOM grid rules mirroring `@pierre/diffs`
 * (`overflow: 'wrap'`) pixel-for-pixel so dimensions and text positions stay
 * identical when upgrading from plain fallback rows to Shadow DOM Pierre.
 *
 * Kept separate from `~/components/chat/syntaxTokenColors.css.ts` because
 * vanilla-extract forbids runtime `.tsx` imports from a `.css.ts` module that
 * exports functions (`codeSurface`).
 */
export const plainCodeGridRule: StyleRule = {
  display: 'grid',
  gridTemplateColumns: 'minmax(min-content, max-content) 1fr',
  paddingBlock: 'var(--diffs-gap-block)',
  tabSize: `var(--diffs-tab-size, ${PIERRE_TAB_SIZE})`,
}

export const plainCodeGrid = style(plainCodeGridRule)

export const plainCodeRow = style({
  display: 'contents',
})

export const plainCodeAnnotationRow = style({
  gridColumn: '1 / -1',
  whiteSpace: 'normal',
  minWidth: 0,
})

/**
 * Shared gutter and content base rules kept as `StyleRule` objects rather than
 * compiled classes because vanilla-extract only guarantees rule order within a
 * single file, and consumer stylesheets declare color/background overrides
 * (`diffPlainAdded`, `codeViewElision`, etc.) that must follow these bases.
 */
export const plainCodeGutterBaseRule: StyleRule = {
  boxSizing: 'content-box',
  position: 'relative',
  userSelect: 'none',
  borderRight: '2px solid var(--code-background)',
  backgroundColor: 'var(--code-background)',
}

export const plainCodeGutterCellRule: StyleRule = {
  ...plainCodeGutterBaseRule,
  textAlign: 'right',
  color: 'var(--code-muted-foreground)',
  paddingLeft: '2ch',
  paddingRight: '1ch',
  selectors: {
    '&[data-selected-line]': {
      backgroundColor: 'color-mix(in srgb, var(--primary) 14%, transparent)',
    },
    '&[data-commented-line]': {
      backgroundColor: 'var(--primary-subtle)',
    },
    '[data-selectable-gutter] &:not([data-elision-row])': {
      cursor: 'pointer',
    },
  },
}

export const plainCodeGutterNumber = style({
  display: 'inline-block',
  position: 'relative',
  zIndex: 1,
  minWidth: 'var(--diffs-min-number-column-width, 3ch)',
  whiteSpace: 'nowrap',
})

export const plainCodeContentBaseRule: StyleRule = {
  position: 'relative',
  minWidth: 0,
  paddingInline: '1ch',
  backgroundColor: 'var(--code-background)',
}

export const plainCodeContentCellRule: StyleRule = {
  ...plainCodeContentBaseRule,
  whiteSpace: 'pre-wrap',
  wordBreak: 'break-word',
  overflowWrap: 'anywhere',
  selectors: {
    '&[data-selected-line]': {
      backgroundColor: 'color-mix(in srgb, var(--primary) 14%, transparent)',
    },
  },
}

/** Inline marker matching Pierre's `[data-expand-line]` button box on lines cut at `PIERRE_TOKENIZE_MAX_LINE_LENGTH`. */
export const plainCodeExpandLine = style({
  display: 'inline-block',
  verticalAlign: '-0.1lh',
  width: '1.1lh',
  height: '0.6lh',
  marginInline: '0.5ch',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--code-foreground)',
  opacity: 0.75,
  userSelect: 'none',
})

/**
 * Off-flow host styling while a newly mounted `<diffs-container>` awaits its
 * first `onPostRender` paint (for example during cold `WorkerPoolManager`
 * initialization). Keeps the host connected and full-width without taking
 * vertical space so the plain fallback holds the exact box height until swap.
 */
export const pierrePrePaintHost = style({
  position: 'absolute',
  top: 0,
  left: 0,
  right: 0,
  height: 0,
  visibility: 'hidden',
  pointerEvents: 'none',
  overflow: 'hidden',
})
