import { style } from '@vanilla-extract/css'

/**
 * The workers list fills the width of its section, so a row clips its name.
 *
 * `sectionItems` in `~/components/workspace/workspaceList.css.ts` sizes to its
 * widest row instead, which lets the workspace tree scroll sideways to reveal a
 * deep path. A worker row has no depth to reveal that way, and that width made
 * the ellipsis on the name unreachable. This is a separate declaration rather
 * than an override of `sectionItems`, because a rule that overrides a rule in
 * another stylesheet wins or loses on the order the bundler emits them.
 */
export const workerItems = style({
  display: 'flex',
  flexDirection: 'column',
  width: '100%',
})

// The dot's shape is the shared one in `~/styles/shared.css.ts`, which the
// background tasks section uses as well. Only this palette is specific here.
export const statusConnected = style({
  background: 'var(--success)',
})

export const statusDisconnected = style({
  background: 'var(--danger)',
})

export const statusWarning = style({
  background: 'var(--warning)',
})

export const chevronSpacer = style({
  flexShrink: 0,
  width: '14px',
})

export const sshBadge = style({
  flexShrink: 0,
  padding: '0 var(--space-1)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--muted)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  letterSpacing: '0.02em',
  lineHeight: '1.4',
})

export const sshSubtitle = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  paddingLeft: 'calc(var(--space-1) + 14px + var(--space-1))',
  paddingRight: 'var(--space-2)',
  paddingBottom: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  minWidth: 0,
})

export const sshSubtitleText = style({
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const sshSubtitleWarning = style({
  color: 'var(--warning-text)',
})

export const sshSubtitleError = style({
  color: 'var(--danger-text)',
})

export const sshInlineAction = style({
  flexShrink: 0,
  padding: '0 var(--space-2)',
  height: '20px',
  fontSize: 'var(--text-8)',
  lineHeight: '1',
})

export const retrySubtitle = style([
  sshSubtitle,
  {
    flexWrap: 'wrap',
    rowGap: 'var(--space-1)',
  },
])

export const retryText = style({
  flex: '1 1 8em',
  minWidth: 'min(8em, 100%)',
  overflowWrap: 'anywhere',
})

export const retryAction = style([
  sshInlineAction,
  {
    marginLeft: 'auto',
    maxWidth: '100%',
    gap: 'var(--space-1)',
    selectors: {
      '&[aria-disabled="true"]': {
        cursor: 'default',
        color: 'var(--muted-foreground)',
      },
    },
  },
])

export const sshSpinnerSlot = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
})

export const sshRemoveOptions = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  marginTop: 'var(--space-3)',
})

export const sshRemoveCheckbox = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  cursor: 'pointer',
})

export const tunnelItem = style({
  cursor: 'default',
  paddingLeft: '20px',
})

export const tunnelIcon = style({
  flexShrink: 0,
  color: 'var(--muted-foreground)',
})

/**
 * The detail block under a stopped tunnel row. It sits in the row's indent so it
 * reads as part of that tunnel rather than as a sibling row.
 */
export const tunnelStopped = style({
  paddingLeft: '20px',
  paddingBottom: 'var(--space-1)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})

export const tunnelStoppedReason = style({
  color: 'var(--danger-text)',
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
})

export const tunnelStoppedActions = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-1)',
})

export const emptyWrap = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  paddingBottom: 'var(--space-2)',
})

export const emptyLabel = style({
  padding: 'var(--space-1) var(--space-3) 0',
  fontSize: 'var(--text-7)',
  color: 'var(--faint-foreground)',
  fontStyle: 'italic',
})

export const emptyStarting = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-4)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const emptyActions = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-1)',
  paddingInline: 'var(--space-3)',
})

export const emptyActionButton = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: 'var(--space-1) var(--space-2)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.25,
})

export const mismatchVersions = style({
  display: 'grid',
  gridTemplateColumns: 'auto 1fr',
  gap: 'var(--space-1) var(--space-3)',
  marginBlock: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--secondary)',
  border: '1px solid var(--border)',
  fontSize: 'var(--text-7)',
})

export const mismatchVersionLabel = style({
  color: 'var(--muted-foreground)',
  fontWeight: 'var(--font-medium)',
})

export const mismatchVersionValue = style({
  fontFamily: 'var(--font-mono)',
  color: 'var(--foreground)',
  overflowWrap: 'anywhere',
})

export const mismatchCliRow = style({
  marginTop: 'var(--space-2)',
})
