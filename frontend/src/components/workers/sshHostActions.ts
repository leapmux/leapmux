import type { ManagedSshHost } from '~/api/sshHosts'

/**
 * Bundled SSH host lifecycle callbacks threaded from `useWorkerSection`
 * through the sidebar shell down to `WorkerSectionContent` and
 * `WorkerContextMenu`.
 */
export interface SshHostActions {
  onOpenConnect: () => void
  onConnect: (entry: ManagedSshHost) => void
  onReconnect: (entry: ManagedSshHost) => Promise<void>
  onDisconnect: (entry: ManagedSshHost) => void
  onEdit: (entry: ManagedSshHost) => void
  onRemove: (entry: ManagedSshHost) => void
  onVerifyKey: (entry: ManagedSshHost) => void
  onUpdateWorker?: (entry: ManagedSshHost) => void
  onForgetPassword?: (entry: ManagedSshHost) => void
}
