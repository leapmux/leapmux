import type { Component } from 'solid-js'
import type { KeyPinDecision, KeyPinExpectedSource } from '~/lib/keyPinStore'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ConfirmButton } from './ConfirmButton'
import { Dialog } from './Dialog'
import { WorkerKeyComparison } from './WorkerKeyComparison'

interface KeyPinMismatchDialogProps {
  workerId: string
  expectedPublicKeyHex: string
  actualPublicKeyHex: string
  expectedSource: KeyPinExpectedSource
  resolve: (decision: KeyPinDecision) => void
}

export const KeyPinMismatchDialog: Component<KeyPinMismatchDialogProps> = (props) => {
  const handleReject = () => {
    props.resolve('reject')
  }

  const handleAccept = () => {
    props.resolve('accept')
  }

  return (
    <Dialog title="Worker public key changed" wide data-testid="key-pin-mismatch-dialog" onClose={handleReject}>
      <section>
        <p>
          The key announced for Worker
          {' '}
          <code>{props.workerId}</code>
          {' '}
          {props.expectedSource === 'tunnel-expectation'
            ? ' differs from the key expected by this tunnel operation.'
            : ' differs from the key saved in this browser.'}
          {' '}
          Compare the announced public key and SHA-256 digest with the values printed on the Worker console before accepting.
        </p>
        <WorkerKeyComparison
          expectedPublicKeyHex={props.expectedPublicKeyHex}
          announcedPublicKeyHex={props.actualPublicKeyHex}
        />
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" onClick={handleReject} data-testid="key-pin-reject">
          Reject
        </button>
        <ConfirmButton data-variant="danger" onClick={handleAccept} data-testid="key-pin-accept">
          Accept
        </ConfirmButton>
      </footer>
    </Dialog>
  )
}
