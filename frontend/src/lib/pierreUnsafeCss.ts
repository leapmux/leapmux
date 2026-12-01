/**
 * Shadow DOM stylesheet injected into `@pierre/diffs` `File` and `FileDiff`
 * hosts via `options.unsafeCSS` (evaluated inside `@layer unsafe`, outranking
 * `@pierre/diffs`'s `@layer base`).
 *
 * Aligns Pierre's host surface, diff row tints, spacing, and wrapping rules
 * with LeapMux's Warm Precision tokens (`--code-*`, `--lm-diffs-bg-*`,
 * `--space-*`) without Pierre's double-mix or two-tone gutter seam.
 */
export const PIERRE_SURFACE_UNSAFE_CSS = `
:host {
  --diffs-bg: var(--code-background);
  --diffs-fg: var(--code-foreground);
  --diffs-bg-deletion: var(--lm-diffs-bg-deletion);
  --diffs-gap-block: var(--space-1);
  --diffs-gap-inline: var(--space-2);
  font-variant-ligatures: none;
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

[data-line] {
  overflow-wrap: anywhere;
}

[data-elision-row] {
  color: var(--diffs-fg-number);
  font-style: italic;
}
`
