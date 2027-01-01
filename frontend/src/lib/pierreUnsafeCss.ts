/**
 * Shadow DOM stylesheets injected into `@pierre/diffs` `File` and `FileDiff`
 * hosts via `options.unsafeCSS` (evaluated inside `@layer unsafe`, outranking
 * `@pierre/diffs`'s `@layer base`).
 *
 * Aligns Pierre's host surface, diff row tints, spacing, corner radii, and
 * wrapping rules with LeapMux's Warm Precision tokens (`--code-*`,
 * `--lm-diffs-bg-*`, `--diffs-gap-block`, `--radius-small`) without Pierre's
 * double-mix or two-tone gutter seam.
 */
const PIERRE_SHARED_UNSAFE_CSS = `
:host {
  --diffs-bg: var(--code-background);
  --diffs-fg: var(--code-foreground);
  font-variant-ligatures: none;
}

/* Pierre declares overflow: scroll clip + scrollbar-gutter: stable +
 * ::-webkit-scrollbar on [data-code]. WebKit coerces scroll/clip to
 * scroll/hidden and reserves a 17px classic vertical scrollbar gutter on the
 * right edge (ignoring ::-webkit-scrollbar width: 0), plus a 6px horizontal
 * track at the bottom even in wrap mode. */
[data-code] {
  scrollbar-gutter: auto;
}

[data-overflow="wrap"] [data-code] {
  overflow: clip;
  padding-bottom: var(--diffs-gap-block);
}

[data-line] {
  overflow-wrap: anywhere;
}

[data-expand-line] {
  border-radius: var(--radius-small);
}
[data-column-number][data-commented-line] {
  background-color: var(--primary-subtle);
}

[data-line-annotation] {
  white-space: normal;
}

/* Keep the annotation row gutter and surrounding padding on the clean page
 * background so Pierre's context tint and hover mix never muddy or flash the
 * inline comment card mounted inside it. */
[data-line-annotation],
[data-gutter-buffer='annotation'] {
  --diffs-annotation-bg: var(--diffs-bg);
  --diffs-computed-decoration-bg: var(--diffs-bg);
  --diffs-hover-mix-target: var(--diffs-bg);
  background-color: var(--diffs-bg);
}

[data-line-annotation][data-hovered],
[data-gutter-buffer='annotation'][data-hovered] {
  background-color: var(--diffs-bg);
}

/* An inline card on a narrow view covers the line numbers also, and both halves of a split diff. A percentage of
 * the margin is the width of the code column, which ends at the right edge. Only the deletions of a split diff
 * end in the middle. markLoneAnnotations excludes a row of a split diff with a card in each half, because one
 * card would cover the other. The z-index paints the card above the line numbers. */
[data-overflow='wrap']:has([data-annotation-content] slot) {
  container: lm-annotations / inline-size;
}

@container lm-annotations (max-width: 48rem) {
  :is([data-file], [data-diff-type='single']) [data-line-annotation],
  [data-lone-annotation] {
    z-index: 5;
  }

  :is([data-file], [data-diff-type='single']) [data-annotation-content],
  [data-lone-annotation] [data-annotation-content] {
    flex: none;
    width: 100cqi;
    margin-inline-start: calc(100% - 100cqi);
  }

  [data-diff-type='split'] [data-deletions] [data-lone-annotation] [data-annotation-content] {
    margin-inline-start: calc(100% - 50cqi);
  }
}

::highlight(leapmux-search) {
  background-color: color-mix(in oklab, var(--warning) 28%, transparent);
  color: inherit;
}

::highlight(leapmux-search-active) {
  background-color: color-mix(in oklab, var(--primary) 34%, transparent);
  color: inherit;
}
`

/** Shadow DOM overrides for `@pierre/diffs` `File` hosts (`ReadResultView`). */
export const PIERRE_FILE_UNSAFE_CSS = `${PIERRE_SHARED_UNSAFE_CSS}
[data-elision-row] {
  color: var(--diffs-fg-number);
  font-style: italic;
}

[data-column-number][data-selected-line],
[data-line][data-selected-line] {
  background-color: color-mix(in srgb, var(--primary) 14%, transparent);
}

[data-interactive-line-numbers] [data-column-number] {
  cursor: pointer;
}
`

/** Shadow DOM overrides for `@pierre/diffs` `FileDiff` hosts (`DiffView`). */
export const PIERRE_DIFF_UNSAFE_CSS = `${PIERRE_SHARED_UNSAFE_CSS}
:host {
  --diffs-bg-deletion: var(--lm-diffs-bg-deletion);
}

[data-background] [data-line][data-line-type="change-addition"],
[data-background] [data-column-number][data-line-type="change-addition"],
[data-background] [data-gutter-buffer][data-line-type="change-addition"],
[data-background] [data-no-newline][data-line-type="change-addition"] {
  --diffs-computed-diff-line-bg: var(--lm-diffs-bg-addition);
}

[data-background] [data-line][data-line-type="change-deletion"],
[data-background] [data-column-number][data-line-type="change-deletion"],
[data-background] [data-gutter-buffer][data-line-type="change-deletion"],
[data-background] [data-no-newline][data-line-type="change-deletion"] {
  --diffs-computed-diff-line-bg: var(--lm-diffs-bg-deletion);
}

/* Keep the control column and its gutter divider when the gap cannot expand. */
:is([data-unified], [data-deletions]) [data-gutter] [data-separator='line-info']:not([data-expand-index]) [data-separator-wrapper]::before {
  content: '';
  box-sizing: border-box;
  flex: 0 0 var(--lm-diffs-separator-control-width);
  align-self: stretch;
  background-color: var(--diffs-bg-separator);
  border-inline-end: var(--diffs-gap-style, 2px solid var(--diffs-bg));
  border-start-start-radius: var(--radius-small);
  border-end-start-radius: var(--radius-small);
}

:is([data-unified], [data-deletions]) [data-gutter] [data-separator='line-info']:not([data-expand-index]) [data-separator-content] {
  border-start-start-radius: 0;
  border-end-start-radius: 0;
}

/* Reveal Pierre's built-in "Expand all" control on chunked hunk separators
 * (gaps larger than expansionLineCount), keeping duplicated right-column and
 * content-column copies hidden as @layer base does. */
[data-unified] [data-gutter] [data-separator='line-info'][data-expand-index] [data-separator-wrapper]:has([data-expand-all-button]) {
  grid-template-columns: var(--lm-diffs-separator-control-width) minmax(0, 1fr) auto;
}

[data-unified] [data-gutter] [data-separator='line-info'][data-expand-index] [data-separator-wrapper][data-separator-multi-button]:has([data-expand-all-button]) {
  grid-template-columns: repeat(2, var(--lm-diffs-separator-control-width)) minmax(0, 1fr) auto;
}

[data-deletions] [data-gutter] [data-separator='line-info'][data-expand-index] [data-separator-wrapper]:has([data-expand-all-button]) {
  grid-template-columns: var(--lm-diffs-separator-control-width) max-content max-content;
}

[data-deletions] [data-gutter] [data-separator='line-info'][data-expand-index] [data-separator-wrapper][data-separator-multi-button]:has([data-expand-all-button]) {
  grid-template-columns: repeat(2, var(--lm-diffs-separator-control-width)) max-content max-content;
}

[data-unified] [data-gutter] [data-separator='line-info'][data-expand-index] [data-separator-wrapper]:has([data-expand-all-button]) [data-separator-content] {
  min-width: 0;
  border-top-right-radius: unset;
  border-bottom-right-radius: unset;
}

[data-unified] [data-gutter] [data-separator-wrapper] [data-expand-all-button],
[data-deletions] [data-gutter] [data-separator-wrapper] [data-expand-all-button] {
  display: flex;
  padding: 0 1ch;
  white-space: nowrap;
  border-left: 2px solid var(--diffs-bg);
}

[data-gutter] [data-separator='line-info'] [data-separator-content] {
  border-top-left-radius: var(--radius-small);
  border-bottom-left-radius: var(--radius-small);
}

[data-unified] [data-separator='line-info'] [data-separator-wrapper] [data-separator-content] {
  border-radius: var(--radius-small);
}

[data-separator='line-info'][data-expand-index] [data-separator-wrapper] [data-separator-content] {
  border-top-left-radius: unset;
  border-bottom-left-radius: unset;
}

[data-separator='line-info'] [data-separator-wrapper] :is([data-expand-both], [data-expand-down], [data-expand-up]) {
  border-top-left-radius: var(--radius-small);
  border-bottom-left-radius: var(--radius-small);
}

[data-separator='line-info'] [data-separator-wrapper][data-separator-multi-button] [data-expand-down] {
  border-top-left-radius: unset;
  border-bottom-left-radius: unset;
}

[data-additions] [data-gutter] [data-separator='line-info'] [data-separator-wrapper],
[data-overflow='wrap'] [data-additions] [data-content] [data-separator='line-info'] [data-separator-wrapper] {
  border-top-right-radius: var(--radius-small);
  border-bottom-right-radius: var(--radius-small);
}

[data-unified] [data-gutter] [data-separator='line-info'] [data-separator-wrapper] [data-expand-all-button] {
  border-right: 0;
  border-top-right-radius: var(--radius-small);
  border-bottom-right-radius: var(--radius-small);
}

@media (pointer: fine) {
  [data-unified] [data-gutter] [data-separator='line-info'][data-expand-index] [data-separator-wrapper][data-separator-multi-button]:has([data-expand-all-button]) {
    grid-template-columns: var(--lm-diffs-separator-control-width) minmax(0, 1fr) auto;
  }

  [data-deletions] [data-gutter] [data-separator='line-info'][data-expand-index] [data-separator-wrapper][data-separator-multi-button]:has([data-expand-all-button]) {
    grid-template-columns: var(--lm-diffs-separator-control-width) max-content max-content;
  }

  [data-unified] [data-gutter] [data-separator-wrapper][data-separator-multi-button] [data-expand-all-button],
  [data-deletions] [data-gutter] [data-separator-wrapper][data-separator-multi-button] [data-expand-all-button] {
    grid-column: 3;
    grid-row: 1 / -1;
  }

  [data-separator='line-info'] [data-separator-wrapper][data-separator-multi-button] [data-expand-up] {
    border-top-left-radius: var(--radius-small);
    border-bottom-left-radius: unset;
  }

  [data-separator='line-info'] [data-separator-wrapper][data-separator-multi-button] [data-expand-down] {
    border-top-left-radius: unset;
    border-bottom-left-radius: var(--radius-small);
  }
}
`
