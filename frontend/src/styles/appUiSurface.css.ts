import { HOVER_VEIL_EXPR } from '~/generated/contracts/design-tokens'

/**
 * Restore the app UI theme tokens that `codeSurfaceTheme` repoints to
 * `--code-*` on `.diffContainer` and `.codeViewContainer`. Without this reset,
 * a card between the lines of a file inherits `--code-card` (a 15% foreground tint
 * meant for small code-block chips) and mixes syntax-theme polarity with app UI tokens.
 */
export const appUiSurfaceReset = {
  colorScheme: 'var(--ui-color-scheme)',
  vars: {
    '--background': 'var(--ui-background)',
    '--foreground': 'var(--ui-foreground)',
    '--hover-veil': HOVER_VEIL_EXPR,
    '--card': 'var(--ui-card)',
    '--border': 'var(--ui-border)',
    '--muted-foreground': 'var(--ui-muted-foreground)',
    '--faint-foreground': 'var(--ui-faint-foreground)',
    '--accent': 'var(--ui-accent)',
    '--danger': 'var(--ui-danger)',
    '--success': 'var(--ui-success)',
  },
} as const
