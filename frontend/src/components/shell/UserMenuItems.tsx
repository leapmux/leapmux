import type { Component } from 'solid-js'
import { useNavigate } from '@solidjs/router'
import { createEffect, Show, useContext } from 'solid-js'
import { DropdownMenuItemContent, DropdownMenuOpen } from '~/components/common/DropdownMenu'
import { DEVTOOLS_ATTENTION_DESCRIPTION, DevtoolsAttentionDot } from '~/components/settings/devtools/DevtoolsAttentionDot'
import { useAuth } from '~/context/AuthContext'
import { useLogOut } from '~/hooks/useLogOut'
import { requestDesktopSwitchMode } from '~/lib/localStopConfirm'
import { optionalProp } from '~/lib/optionalProp'
import { getShortcutHintsText } from '~/lib/shortcuts/display'
import { isAutoAuthenticated, isDesktopApp } from '~/lib/systemInfo'
import { checkDevtoolsAttention, devtoolsAttention } from '~/stores/devtoolsAttention'
import { dangerMenuItem } from '~/styles/shared.css'
import { openPreferences, setShowAboutDialog, setShowTroubleshootingDialog } from './UserMenuState'

export const AppAboutMenuItem: Component = () => (
  <button type="button" role="menuitem" onClick={() => setShowAboutDialog(true)}>
    {isDesktopApp()
      ? 'About LeapMux Desktop…'
      : 'About…'}
  </button>
)

export const AppTroubleshootingMenuItem: Component = () => (
  <button type="button" role="menuitem" onClick={() => setShowTroubleshootingDialog(true)}>
    Troubleshooting…
  </button>
)

export const UserMenuItems: Component = () => {
  const auth = useAuth()
  const navigate = useNavigate()
  const logOut = useLogOut()
  const open = useContext(DropdownMenuOpen)
  const attention = () => devtoolsAttention(auth.workerTrustScope().signal).routes().size > 0
  createEffect(() => {
    if (open?.())
      checkDevtoolsAttention(auth.workerTrustScope())
  })

  const handleLogOut = async () => {
    if (await logOut.run() && !auth.user())
      navigate('/login', { replace: true })
  }

  const handleSwitchMode = () => {
    void requestDesktopSwitchMode()
  }

  return (
    <>
      <AppAboutMenuItem />
      <button
        type="button"
        role="menuitem"
        aria-description={attention()
          ? DEVTOOLS_ATTENTION_DESCRIPTION
          : undefined}
        onClick={() => openPreferences('devtools')}
      >
        Developer Tools…
        <Show when={attention()}><DevtoolsAttentionDot /></Show>
      </button>
      <button type="button" role="menuitem" onClick={() => openPreferences()}>
        <DropdownMenuItemContent
          label="Preferences…"
          {...optionalProp('detail', getShortcutHintsText('app.openPreferences'))}
        />
      </button>
      <AppTroubleshootingMenuItem />

      {/*
        * isAutoAuthenticated, not isSoloMode. Log out ends a SESSION, and a
        * credential-free connection holds none: the desktop app's local socket,
        * or a solo hub whose account has no password yet. Signing out there
        * lands on /login, which sends the visitor straight back.
        *
        * A solo hub whose account HOLDS a password is the other case, and it
        * needs the item: its network callers sign in with a real session, and
        * without this they could never end one.
        */}
      <Show when={!isAutoAuthenticated()}>
        <hr />
        <button type="button" role="menuitem" class={dangerMenuItem} onClick={() => void handleLogOut()}>
          {logOut.asks()
            ? 'Log Out…'
            : 'Log Out'}
        </button>
      </Show>

      <Show when={isDesktopApp()}>
        <hr />
        <button type="button" role="menuitem" onClick={handleSwitchMode}>
          Switch Mode…
        </button>
      </Show>
    </>
  )
}
