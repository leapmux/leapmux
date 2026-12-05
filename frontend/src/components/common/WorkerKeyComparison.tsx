import type { Component } from 'solid-js'
import { keyFingerprintHex } from '~/lib/fingerprint'
import { KeyMaterial } from './KeyMaterial'
import * as styles from './KeyMaterial.css'

interface WorkerKeyComparisonProps {
  expectedPublicKeyHex: string
  announcedPublicKeyHex: string
}

export const WorkerKeyComparison: Component<WorkerKeyComparisonProps> = props => (
  <div class={styles.comparison}>
    <section class={styles.bundle} aria-label="Expected Worker key">
      <strong>Expected</strong>
      <KeyMaterial label="SHA-256" copyLabel="Copy expected SHA-256 digest" value={keyFingerprintHex(props.expectedPublicKeyHex)} testId="expected-fingerprint" />
      <KeyMaterial label="Full public key" copyLabel="Copy expected public key" value={props.expectedPublicKeyHex} testId="expected-public-key" scrollable />
    </section>
    <section class={styles.bundle} aria-label="Announced Worker key">
      <strong>Announced</strong>
      <KeyMaterial label="SHA-256" copyLabel="Copy announced SHA-256 digest" value={keyFingerprintHex(props.announcedPublicKeyHex)} testId="actual-fingerprint" />
      <KeyMaterial label="Full public key" copyLabel="Copy announced public key" value={props.announcedPublicKeyHex} testId="actual-public-key" scrollable />
    </section>
  </div>
)
