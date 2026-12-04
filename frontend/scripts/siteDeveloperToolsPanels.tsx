import type { SetupDestination } from '../src/api/developerTools'
import type { ReviewedDestination } from '../src/components/settings/developerTools/SetupReview'
import { create } from '@bufbuild/protobuf'
import { render } from 'solid-js/web'
import { DestinationPicker } from '../src/components/settings/developerTools/DestinationPicker'
import * as styles from '../src/components/settings/developerTools/DeveloperTools.css'
import { SetupReview } from '../src/components/settings/developerTools/SetupReview'
import { SetupStatus } from '../src/components/settings/developerTools/SetupStatus'
import { InspectSetupResponseSchema, PreviewSetupResponseSchema, SetupAction, SetupDirectory, SetupShell, SetupState } from '../src/generated/proto/leapmux/v1/setup_pb'
import { defaultTheme } from '../src/styles/themes/default'
import '@knadh/oat/oat.min.css'
import '../src/styles/global.css'

const windows = create(InspectSetupResponseSchema, {
  account: 'dev',
  hostname: 'build-win',
  os: 'Windows',
  home: 'C:\\Users\\dev',
  destinationId: 'windows',
  resources: [
    {
      name: 'lmx.exe',
      path: 'C:\\Users\\dev\\AppData\\Local\\LeapMux\\bin\\lmx.exe',
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.USER },
      },
      state: SetupState.ABSENT,
    },
    {
      name: 'PowerShell profile',
      key: {
        option: { case: 'startupProfileId', value: 'windows-powershell' },
      },
      state: SetupState.NEEDS_REVIEW,
      reason: 'Confirm the profile in the intended PowerShell host.',
    },
    {
      name: 'leapmux-review',
      key: {
        option: { case: 'skillName', value: 'leapmux-review' },
      },
      state: SetupState.MODIFIED,
    },
  ],
})
const linux = create(InspectSetupResponseSchema, {
  account: 'builder',
  hostname: 'build-linux',
  os: 'Linux',
  home: '/home/builder',
  destinationId: 'linux',
  resources: [
    {
      name: 'lmx',
      path: '/home/builder/.local/bin/lmx',
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.USER },
      },
      state: SetupState.CURRENT,
    },
    {
      name: 'zsh completion',
      key: {
        option: { case: 'completion', value: SetupShell.ZSH },
      },
      state: SetupState.UNVERIFIED,
      path: '/home/builder/.zsh/completions/_leapmux',
    },
    {
      name: 'leapmux-review',
      key: {
        option: { case: 'skillName', value: 'leapmux-review' },
      },
      state: SetupState.CURRENT,
    },
  ],
})
const ds: SetupDestination[] = [linux, windows].map(inv => ({
  route: inv.destinationId,
  label: `${inv.os} build · ${inv.account}@${inv.hostname}`,
  online: true,
  inventory: inv,
}))
const reviews: ReviewedDestination[] = ds.map(d => ({
  destination: d,
  preview: create(PreviewSetupResponseSchema, {
    destinationId: d.route,
    notes: d.route === 'windows'
      ? ['Confirm the PowerShell profile before editing its startup file.']
      : [],
    changes: d.route === 'linux'
      ? [
          {
            action: SetupAction.EDIT_PROFILE,
            backsUpOriginal: true,
            summary: 'Update the zsh startup file.',
            paths: ['/home/builder/.zshrc'],
            diff: '+fpath=(\'/home/builder/.zsh/completions\' $fpath)',
            actionable: true,
          },
        ]
      : [
          {
            action: SetupAction.INSTALL_COMMAND,
            summary: 'Install both commands in the user CLI directory.',
            paths: ['C:\\Users\\dev\\AppData\\Local\\LeapMux\\bin\\leapmux.exe', 'C:\\Users\\dev\\AppData\\Local\\LeapMux\\bin\\lmx.exe'],
            actionable: true,
          },
        ],
  }),
}))
function readOnly(): never {
  throw new Error('Documentation previews are read-only.')
}
const params = new URLSearchParams(location.search)
document.documentElement.setAttribute('data-ui-light', defaultTheme.defaults.light)
document.documentElement.setAttribute('data-ui-dark', defaultTheme.defaults.dark)
document.documentElement.setAttribute('data-theme', params.get('theme') === 'dark'
  ? 'dark'
  : 'light')
render(() => (
  <main class={styles.panel} style={{ 'padding': 'var(--space-6)', 'max-width': '46rem', 'margin': 'auto' }}>
    <h2>Developer tools</h2>
    {params.get('view') === 'review'
      ? <SetupReview rows={reviews} disabled={false} onEdit={readOnly} onApply={readOnly} onRepair={readOnly} onInspectProfile={readOnly} />
      : (
          <>
            <p>Inspect and set up tools on the selected machines.</p>
            <DestinationPicker choices={ds} selected={ds.map(d => d.route)} onChange={readOnly} />
            <SetupStatus selected={ds} busy={false} refresh={readOnly} history={readOnly} edit={readOnly} repair={readOnly} verify={readOnly} suggestions={readOnly} startupUpdates={readOnly} />
          </>
        )}
  </main>
), document.body)
