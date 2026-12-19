import { keyframes, style } from '@vanilla-extract/css'

export {
  chevron,
  chevronExpanded,
  chevronPlaceholder,
  childrenInner,
  childrenWrapper,
  childrenWrapperExpanded,
  node,
  nodeSelected,
} from './sharedTree.css'

/** Duration of the temporary visual cue shown on a revealed directory row. */
export const REVEAL_CUE_DURATION_MS = 1400

const revealCuePulse = keyframes({
  '0%': {
    backgroundColor: 'color-mix(in srgb, var(--primary) 22%, transparent)',
    boxShadow: 'inset 0 0 0 1.5px var(--primary)',
  },
  '45%': {
    backgroundColor: 'color-mix(in srgb, var(--primary) 16%, transparent)',
    boxShadow: 'inset 0 0 0 1.5px var(--primary)',
  },
  '100%': {
    backgroundColor: 'transparent',
    boxShadow: 'inset 0 0 0 1.5px transparent',
  },
})

export const nodeRevealCue = style({
  'animation': `${revealCuePulse} ${REVEAL_CUE_DURATION_MS}ms ease-out`,
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      animation: 'none',
      backgroundColor: 'color-mix(in srgb, var(--primary) 14%, transparent)',
      boxShadow: 'inset 0 0 0 1.5px var(--primary)',
    },
  },
})

// One sizing rule, because both parents are flex columns: the sidebar's
// `treeContent` and the dialog's `treeContainer`. `flex: 1` claims whatever the
// parent has left -- the whole box in the sidebar, and what the path input
// leaves in the dialog.
export const container = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: 0,
  overflow: 'hidden',
})

export const tree = style({
  flex: 1,
  overflow: 'auto',
  padding: 'var(--space-1) 0',
})

/** Inner wrapper that sizes to the widest node, enabling horizontal scroll. */
export const treeInner = style({
  minWidth: '100%',
  width: 'max-content',
})

export const folderIcon = style({
  flexShrink: 0,
  color: 'var(--sidebar-icon)',
})

export const fileIcon = style({
  flexShrink: 0,
  color: 'var(--sidebar-meta)',
})

// Git-status icon color overrides (applied to folder/file icons).
export const iconStaged = style({ color: 'var(--sidebar-added)' })
export const iconUnstaged = style({ color: 'var(--sidebar-untracked)' })
export const iconUntracked = style({ color: 'var(--sidebar-added)' })
export const iconConflict = style({ color: 'var(--sidebar-deleted)' })
export const iconDirChanged = style({ color: 'var(--sidebar-untracked)' })

export const nodeName = style({
  whiteSpace: 'nowrap',
})

export const nodeNameMuted = style([
  nodeName,
  {
    color: 'var(--sidebar-meta)',
  },
])

export const loadingState = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  padding: 'var(--space-6)',
  color: 'var(--faint-foreground)',
  fontSize: 'var(--text-7)',
})

export const loadingInline = style({
  fontSize: 'var(--text-7)',
  color: 'var(--faint-foreground)',
  padding: '2px var(--space-2)',
})

export const errorState = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  padding: 'var(--space-6)',
  color: 'var(--danger)',
  fontSize: 'var(--text-7)',
})

export const emptyInline = style({
  fontSize: 'var(--text-7)',
  color: 'var(--faint-foreground)',
  padding: '2px var(--space-2)',
})
