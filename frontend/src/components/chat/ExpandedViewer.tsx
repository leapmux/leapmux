import type { JSX } from 'solid-js'
import ExternalLink from 'lucide-solid/icons/external-link'
import { Portal } from 'solid-js/web'
import { Dialog } from '~/components/common/Dialog'
import { IconButton } from '~/components/common/IconButton'
import { expandedBody } from './richMarkdownCard.css'

export function ExpandedViewer(props: {
  title: string
  testId: string
  onClose: () => void
  children: JSX.Element
}) {
  return (
    <Portal>
      <Dialog huge viewer title={props.title} onClose={props.onClose} data-testid={props.testId}>
        <div class={expandedBody}>{props.children}</div>
      </Dialog>
    </Portal>
  )
}

export function OpenInTabButton(props: { close: () => void, open: () => void }) {
  return (
    <IconButton
      icon={ExternalLink}
      size="sm"
      title="Open in Tab"
      onClick={() => {
        const open = props.open
        props.close()
        open()
      }}
    />
  )
}
