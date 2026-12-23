import type { Component } from 'solid-js'
import type { LogOutAnswer, LogOutQuestion } from '~/lib/logOutPrompt'
import { createSignal, createUniqueId, Show } from 'solid-js'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { countBusyTabs, LocalBusyWorkList } from '~/components/desktop/LocalBusyWorkList'
import { pluralize } from '~/lib/plural'
import { isDesktopApp } from '~/lib/systemInfo'
import * as styles from './LogOutDialog.css'

export interface LogOutDialogProps {
  question: LogOutQuestion
  onConfirm: (answer: LogOutAnswer) => void
  onCancel: () => void
}

/** A checkbox whose note is its description, so the accessible name stays the label. */
const Option: Component<{
  label: string
  note: string
  checked: boolean
  onChange: (checked: boolean) => void
  testId: string
}> = (props) => {
  const noteId = `log-out-note-${createUniqueId()}`
  return (
    <div class={styles.option}>
      <label class={styles.optionLabel}>
        <input
          type="checkbox"
          checked={props.checked}
          aria-describedby={noteId}
          data-testid={props.testId}
          onChange={e => props.onChange(e.currentTarget.checked)}
        />
        <span>{props.label}</span>
      </label>
      <span id={noteId} class={styles.optionNote}>{props.note}</span>
    </div>
  )
}

/**
 * The one dialog of a sign-out. It lists the work that the sign-out stops, asks
 * what happens to the data of the account, or does both, so that one click never
 * leads to two dialogs.
 */
export const LogOutDialog: Component<LogOutDialogProps> = (props) => {
  const [deleteData, setDeleteData] = createSignal(false)
  const [remember, setRemember] = createSignal(false)

  return (
    <ConfirmDialog
      title="Log Out"
      confirmLabel={props.question.busyWork
        ? 'Log Out Anyway'
        : 'Log Out'}
      // Two clicks for the loss of running work. The deletion needs no second one:
      // its checkbox is off until the user turns it on.
      danger={props.question.busyWork !== null}
      data-testid="log-out-dialog"
      confirmTestId="log-out-confirm"
      cancelTestId="log-out-cancel"
      onConfirm={() => props.onConfirm({
        deleteData: deleteData(),
        remember: remember(),
      })}
      onCancel={() => props.onCancel()}
    >
      <div class={styles.body}>
        <Show when={props.question.busyWork}>
          {busyWork => (
            <div>
              <p>{`Logging out stops work in ${pluralize(countBusyTabs(busyWork()), 'tab')}:`}</p>
              <LocalBusyWorkList busyWork={busyWork()} action="logout" />
            </div>
          )}
        </Show>
        <Show when={props.question.asksAboutData}>
          <div class={styles.dataQuestion} data-testid="log-out-data-question">
            <p>
              {isDesktopApp()
                ? 'LeapMux keeps some data of your account in this app, so that you find it when you sign in again:'
                : 'LeapMux keeps some data of your account in this browser, so that you find it when you sign in again:'}
            </p>
            <ul>
              <li>Messages that you wrote but did not send</li>
              <li>Closed tabs, and drafts of new tabs</li>
              <li>Titles of tabs, names of Workers, and usage numbers</li>
            </ul>
            <p>
              {isDesktopApp()
                ? 'Another person who uses this app on this computer can read this data.'
                : 'Another person who uses this browser can read this data.'}
            </p>
            <Option
              label={isDesktopApp()
                ? 'Also delete this data from this app'
                : 'Also delete this data from this browser'}
              note="You cannot get an unsent message back. Your preferences for this device and your trusted Worker keys stay."
              checked={deleteData()}
              onChange={setDeleteData}
              testId="log-out-delete-data"
            />
            <Option
              label="Don't ask again"
              note="You can change your choice in Preferences → Advanced."
              checked={remember()}
              onChange={setRemember}
              testId="log-out-remember"
            />
          </div>
        </Show>
      </div>
    </ConfirmDialog>
  )
}
