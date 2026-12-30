import type { JSX } from 'solid-js'
import ExternalLink from 'lucide-solid/icons/external-link'
import { Portal } from 'solid-js/web'
import { Dialog } from '~/components/common/Dialog'
import { IconButton } from '~/components/common/IconButton'

export function ExpandedViewer(props: {
  title: string
  testId: string
  onClose: () => void
  initialFocus?: (() => HTMLElement | undefined) | undefined
  onKeyDown?: ((event: KeyboardEvent) => void) | undefined
  children: JSX.Element
}) {
  return (
    <Portal>
      <Dialog huge viewer title={props.title} onClose={props.onClose} initialFocus={props.initialFocus} onKeyDown={props.onKeyDown} data-testid={props.testId}>
        {props.children}
      </Dialog>
    </Portal>
  )
}

export function OpenInTabButton(props: { close: () => void, open: () => void }) {
  return (
    <IconButton
      icon={ExternalLink}
      size="lg"
      title="Open in Tab"
      onClick={() => {
        const open = props.open
        props.close()
        open()
      }}
    />
  )
}
