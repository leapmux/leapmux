import type { Component } from 'solid-js'
import { keyFingerprintHex } from '~/lib/fingerprint'
import { KeyMaterial } from './KeyMaterial'
import * as styles from './KeyMaterial.css'

interface WorkerKeyComparisonProps {
  expectedPublicKeyHex: string
  announcedPublicKeyHex: string
}

interface WorkerKeySectionProps {
  side: 'expected' | 'announced'
  publicKeyHex: string
}

const WorkerKeySection: Component<WorkerKeySectionProps> = (props) => {
  const expected = () => props.side === 'expected'
  const heading = () => expected()
    ? 'Expected'
    : 'Announced'
  const testPrefix = () => expected()
    ? 'expected'
    : 'actual'
  return (
    <section class={styles.bundle} aria-label={`${heading()} Worker key`}>
      <strong>{heading()}</strong>
      <KeyMaterial
        label="SHA-256"
        copyLabel={`Copy ${props.side} SHA-256 digest`}
        value={keyFingerprintHex(props.publicKeyHex)}
        testId={`${testPrefix()}-fingerprint`}
      />
      <KeyMaterial
        label="Full public key"
        copyLabel={`Copy ${props.side} public key`}
        value={props.publicKeyHex}
        testId={`${testPrefix()}-public-key`}
        scrollable
      />
    </section>
  )
}

export const WorkerKeyComparison: Component<WorkerKeyComparisonProps> = props => (
  <div class={styles.comparison}>
    <WorkerKeySection side="expected" publicKeyHex={props.expectedPublicKeyHex} />
    <WorkerKeySection side="announced" publicKeyHex={props.announcedPublicKeyHex} />
  </div>
)
