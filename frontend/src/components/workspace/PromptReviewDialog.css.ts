import { style } from '@vanilla-extract/css'
import { readOnlyText } from '~/components/common/textParts.css'

/** What the agent says. A long text of it scrolls, so it cannot push the command out of the dialog. */
export const agentText = style({
  maxHeight: '6rem',
  overflowY: 'auto',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const agentNote = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

/** The whole text that an approval approves. It scrolls when it is very long, so the answers stay in view. */
export const approved = style([readOnlyText, {
  minHeight: 0,
  maxHeight: '50vh',
  fontFamily: 'var(--font-mono)',
  tabSize: 2,
}])

// ---- A change of files ----

/** The whole path. A cut one could hide which file it is. */
export const filePath = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  overflowWrap: 'anywhere',
})

export const size = style({ whiteSpace: 'nowrap' })

export const fileNote = style({
  marginTop: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})
