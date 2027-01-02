---
title: "App-Autorisierung"
description: "Registrieren Sie ein Programm, das um Zugriff auf Ihren LeapMux-Hub bittet, legen Sie seine Rechte fest, bürgen Sie dafür und nehmen Sie es außer Betrieb."
type: docs
weight: 10
source_blob: d44b1225168391e90b76bedfef26a345caee0c56
---

Diese Seite zeigt Administratoren, wie sie eine App für alle Personen auf dem Hub registrieren, ihre Berechtigungen einschränken und sie außer Betrieb nehmen. Eine App ist ein Programm, das das Konto einer Person verwendet, nachdem diese Person es erlaubt hat. Auch der Befehl `leapmux` und LeapMux Desktop arbeiten so.

- Wie Sie eine App für Ihr eigenes Konto erlauben oder trennen, beschreibt die Seite [Konto und verbundene Apps](/docs/preferences/account/#connected-apps).
- Wie Sie eine App schreiben, beschreibt die Seite [Eine App für LeapMux entwickeln](/docs/guides/build-an-app/).
- Wie sich Personen mit GitHub oder einem Unternehmenskonto anmelden können, beschreibt die Seite [Anmeldeanbieter](/docs/self-hosting/sign-in-providers/).

## Wer eine App registrieren kann {#who-can-register-an-app}

| Registrierung | Wer sie erstellen kann | Wer die App sehen und erlauben kann |
| --- | --- | --- |
| Privat | Alle Personen, unter **Preferences → Apps** | Nur die Person, die sie registriert hat |
| Hub-weit | Administratoren, unter **Preferences → Administration → Hub-Wide Apps** | Alle Personen auf dem Hub |

Für andere Personen existiert eine private App nicht. Der Hub führt sie nicht auf, und ein Link zu ihr zeigt dieselbe Meldung wie bei einer unbekannten App.

## Eine App für alle registrieren {#register-an-app-for-everybody}

1. Öffnen Sie **Preferences → Administration → Hub-Wide Apps** und klicken Sie auf **Register a Hub-Wide App**.
2. Geben Sie den Namen ein, der angezeigt wird, wenn die App um Zugriff bittet.
3. Geben Sie die Weiterleitungsadressen ein, eine pro Zeile. Der Hub leitet Personen nur an diese Adressen zurück. Die Regeln finden Sie auf der Seite [OAuth-API](/docs/reference/oauth-api/#redirect-addresses).
4. Wählen Sie den Typ. **Public** ist für ein Programm, das Personen installieren. **Confidential** ist für einen Server, der ein Secret sicher aufbewahren kann.
5. Wählen Sie die Berechtigungen, um die die App bitten darf. Wenn eine Berechtigung eine andere einschließt, wählt das Formular die andere ebenfalls aus und sperrt sie. Um die andere zu entfernen, heben Sie zuerst die Auswahl der Berechtigung auf, die sie einschließt.
6. Klicken Sie auf **Register**. Kopieren Sie bei einer Confidential-App jetzt das Secret und klicken Sie auf **Done**. Der Hub kann das Secret nicht noch einmal anzeigen.

Die App erscheint mit ihrer Client-ID in der Liste. Geben Sie diese ID an den Entwickler weiter. Um die App später zu ändern, klicken Sie daneben auf **Edit**.

Dasselbe mit einem Befehl:

```bash
leapmux admin app register "Release board" \
  --redirect-uri https://board.example.com/callback \
  --scope "workspace:read worker:read" \
  --type confidential
```

{{< screenshot src="preferences-apps" alt="Die Kategorie Apps in Preferences: eine leere Liste der verbundenen Apps und drei integrierte Apps unter App registrations. Jede App zeigt ihre Badges, ihre Client-ID, ihre Berechtigungen und Schaltflächen." caption="Jede Registrierung zeigt ihre Berechtigungen und ob ein Administrator für sie bürgt." >}}

## Berechtigungen {#permissions}

Eine Berechtigung gehört zur Registrierung und zur Zustimmung jeder Person. Die Registrierung ist die Obergrenze. Die Person sieht die Berechtigungen, um die die App bittet, und erlaubt alle oder keine.

- **Eine Berechtigung fügt nie ein Recht hinzu.** Eine App kann nur das tun, was die Person tun kann, die sie erlaubt.
- **Eine engere Obergrenze wirkt sofort.** Wenn Sie eine Berechtigung aus einer Registrierung entfernen, verlieren alle bestehenden Zugangsdaten sie mit der nächsten Anfrage. Wenn Sie die Berechtigung wieder hinzufügen, gilt sie wieder für alle Zugangsdaten, die sie vorher hatten.
- **Berechtigungen, die mit `admin:` beginnen, erfordern einen Administrator** auf beiden Seiten: einen, der die App registriert, und einen, der sie erlaubt.
- **Einige Aktionen kann eine App mit keiner Berechtigung ausführen.** Der Abschnitt [Was eine App nie tun kann](/docs/security/authentication/#what-an-app-can-never-do) führt sie auf.

Diese Tabelle zeigt den Text, den eine Person liest, wenn die App um Zugriff bittet. Die meisten dieser Berechtigungen wirken auf einem Worker, über den verschlüsselten Kanal. Welche davon eine App mit einer normalen HTTPS-Anfrage verwenden kann, zeigt die Seite [Eine App für LeapMux entwickeln](/docs/guides/build-an-app/#what-works-over-https).

| Berechtigung | Text auf der Zustimmungsseite | Schließt ein |
| --- | --- | --- |
| `account:read` | Read your profile: your username, your email address and whether you are an administrator. (Ihr Profil lesen: Ihren Benutzernamen, Ihre E-Mail-Adresse und ob Sie Administrator sind.) | |
| `account:write` | Change your profile and your account settings, including your password. (Ihr Profil und Ihre Kontoeinstellungen ändern, einschließlich Ihres Passworts.) | `account:read` |
| `workspace:read` | Read your workspaces, your tabs and your layout. (Ihre Workspaces, Ihre Tabs und Ihr Layout lesen.) | `worker:read` |
| `workspace:write` | Create, rename, move and close your workspaces and tabs. Closing a tab stops its agent or terminal. (Ihre Workspaces und Tabs erstellen, umbenennen, verschieben und schließen. Das Schließen eines Tabs stoppt seinen Agent oder sein Terminal.) | `workspace:read` |
| `worker:read` | List your workers with their system information and their SSH machines, and connect to one. (Ihre Worker mit ihren Systeminformationen und ihren SSH-Rechnern auflisten und sich mit einem Worker verbinden.) | |
| `worker:admin` | Rename and deregister your workers, and manage the keys that let a machine join. (Ihre Worker umbenennen und abmelden und die Schlüssel verwalten, mit denen ein Rechner beitreten kann.) | `worker:read` |
| `worker:setup` | Inspect and update command-line tools, shell startup files and agent skills on your workers. (Befehlszeilentools, Startdateien der Shell und Agent Skills auf Ihren Workern untersuchen und aktualisieren.) | `worker:read` |
| `worker:exec` | Run arbitrary commands on your machines without opening a terminal. (Beliebige Befehle auf Ihren Rechnern ausführen, ohne ein Terminal zu öffnen.) | `worker:read` |
| `agent:read` | Read your coding-agent sessions, including every message in them. (Die Sitzungen Ihrer Coding-Agents lesen, einschließlich jeder Nachricht darin.) | `worker:read` |
| `agent:write` | Send prompts to your coding agents and answer their permission requests. (Prompts an Ihre Coding-Agents senden und deren Genehmigungsanfragen beantworten.) | `agent:read` |
| `memory:read` | Read the shared memory of your agents, including its instructions and roles. (Das gemeinsame Gedächtnis Ihrer Agents lesen, einschließlich seiner Anweisungen und Rollen.) | `worker:read` |
| `memory:write` | Change the shared memory of your agents, including the instructions that every agent follows on all your machines. (Das gemeinsame Gedächtnis Ihrer Agents ändern, einschließlich der Anweisungen, die jeder Agent auf allen Ihren Rechnern befolgt.) | `memory:read` |
| `automation:read` | Read your Automations, their events and their runs. (Ihre Automatisierungen, deren Ereignisse und deren Ausführungen lesen.) | `worker:read` |
| `automation:write` | Create and change Automations. They start agents and run commands on your machines later, also when this app is not connected. (Automatisierungen erstellen und ändern. Sie starten später Agents und führen Befehle auf Ihren Rechnern aus, auch wenn diese App nicht verbunden ist.) | `automation:read`, `worker:exec` |
| `automation:fire` | Start your automations through their Doorbell endpoints. (Ihre Automatisierungen über ihre Doorbell-Endpunkte starten.) | |
| `automation:deposit` | Send sealed events to your automations. (Verschlüsselte Ereignisse an Ihre Automatisierungen senden.) | |
| `artifact:read` | Read your saved artifacts and their revision history. (Ihre gespeicherten Artefakte und deren Versionsverlauf lesen.) | `worker:read` |
| `artifact:write` | Publish, revise, link, hide, or restore your saved artifacts, and open or close artifact viewer tabs. (Ihre gespeicherten Artefakte veröffentlichen, überarbeiten, verknüpfen, ausblenden oder wiederherstellen sowie Tabs zur Anzeige von Artefakten öffnen oder schließen.) | `artifact:read` |
| `terminal:read` | Read the output of your terminal sessions. (Die Ausgabe Ihrer Terminalsitzungen lesen.) | `worker:read` |
| `terminal:write` | Open and control your terminal sessions, including running arbitrary commands. (Ihre Terminalsitzungen öffnen und steuern, einschließlich der Ausführung beliebiger Befehle.) | `terminal:read`, `worker:exec` |
| `file:read` | Browse and read files on your machines. (Dateien auf Ihren Rechnern durchsuchen und lesen.) | `worker:read` |
| `file:write` | Create and replace files on your machines. (Dateien auf Ihren Rechnern erstellen und ersetzen.) | `file:read` |
| `git:read` | Read the git state of your repositories: status, branches, diffs and history. (Den Git-Zustand Ihrer Repositorys lesen: Status, Branches, Diffs und Verlauf.) | `worker:read` |
| `git:write` | Commit, push, and create or delete branches in your repositories. (In Ihren Repositorys committen, pushen und Branches erstellen oder löschen.) | `git:read` |
| `tunnel:open` | Open network connections from inside your private network to any address it can reach. (Netzwerkverbindungen aus Ihrem privaten Netzwerk zu jeder Adresse öffnen, die von dort erreichbar ist.) | `worker:read` |
| `browser:read` | See the pages in your browser tabs, including their text, screenshots, console messages and network requests. (Die Seiten in Ihren Browser-Tabs sehen, einschließlich Text, Screenshots, Konsolenmeldungen und Netzwerkanfragen.) | `worker:read` |
| `browser:write` | Take control of your browser tabs, open pages, click, type, upload files and run scripts in them. (Die Steuerung Ihrer Browser-Tabs übernehmen, darin Seiten öffnen, klicken, tippen, Dateien hochladen und Skripte ausführen.) | `browser:read` |
| `computer:read` | See your desktop screens, window and accessibility metadata, recordings, and Computer Use audit logs on opted-in Workers. (Ihre Desktop-Bildschirme, Fenster- und Bedienungshilfen-Metadaten, Aufzeichnungen und Audit-Logs von Computer Use auf Workern mit aktiviertem Computer Use sehen.) | `worker:read` |
| `computer:write` | Click and type, start programs, and control applications on opted-in Workers. (Klicken, tippen, Programme starten und Anwendungen auf Workern mit aktiviertem Computer Use steuern.) | `computer:read` |
| `computer:admin` | Change Computer Use policy settings, such as mode restrictions and the stop shortcut, within your local opt-in limit. (Richtlinieneinstellungen für Computer Use wie Modusbeschränkungen und das Stopp-Tastenkürzel innerhalb Ihrer lokalen Aktivierungsgrenze ändern.) | `computer:write` |
| `admin:read` | Read this hub's administration: every account, setting, worker and credential. (Die Verwaltungsdaten dieses Hubs lesen: alle Konten, Einstellungen, Worker und Zugangsdaten.) | |
| `admin:users` | Administer every account on this hub, including resetting passwords. (Alle Konten auf diesem Hub verwalten, einschließlich des Zurücksetzens von Passwörtern.) | `admin:read` |
| `admin:settings` | Change this hub's settings, including its security policy and its sign-in providers. (Die Einstellungen dieses Hubs ändern, einschließlich seiner Sicherheitsrichtlinie und seiner Anmeldeanbieter.) | `admin:read` |
| `admin:workers` | Administer every worker on this hub. (Alle Worker auf diesem Hub verwalten.) | `admin:read` |
| `admin:apps` | Register, edit, vouch, retire and delete the hub's app registrations. (Die App-Registrierungen des Hubs anlegen, bearbeiten und löschen, für sie bürgen und sie außer Betrieb nehmen.) | `admin:read` |

Mit `worker:exec`, `terminal:write`, `agent:write`, `automation:write`, `file:write`, `browser:write`, `computer:write`, `computer:admin` und `worker:setup` kann eine App auf einem Rechner mit den Rechten des Worker-Kontos handeln. `file:write` gehört dazu, weil eine App eine Datei schreiben kann, die Ihre Shell ausführt. `automation:write` kann außerdem Agents starten und Befehle ausführen, nachdem sich die App getrennt hat. `computer:read`, `computer:write` und `computer:admin` sind nie im Standard-Berechtigungssatz enthalten und erfordern eine ausdrückliche lokale Aktivierung auf dem Worker-Rechner. Wählen Sie für eine App, die nur Befehle ausführt, `worker:exec`, denn diese Berechtigung gewährt keinen Zugriff auf Terminals. `memory:write` führt selbst nichts aus, aber Ihre Agents befolgen die Anweisungen, die eine solche App schreibt.

Zwei Aktionen in einem [Browser-Tab](/docs/cli/agent-browser/) erfordern eine zweite Berechtigung: `file:read`, um eine Datei des Workers hochzuladen, und `tunnel:open`, um das Netzwerk eines anderen Workers zu verwenden.

## Für eine App bürgen {#vouch-for-an-app}

{{< screenshot src="oauth-consent" alt="Die Seite Authorize an unverified app? für eine App mit dem Namen Deploy Bot. Sie zeigt eine rote Warnung, das Konto, die Adresse, zu der die App zurückkehrt, und eine Liste von Berechtigungen mit Häkchen. Die Schaltflächen sind Deny und Allow." caption="Diese Seite sieht eine Person, wenn niemand für die App gebürgt hat." >}}

Jede neue Registrierung gilt als nicht verifiziert. Die Zustimmungsseite zeigt dann eine Warnung, aber nicht das Symbol der App. Wenn Sie wissen, wer die App betreibt und was sie tut, klicken Sie daneben auf **Vouch** oder führen Sie diesen Befehl aus:

```bash
leapmux admin app verify <client-id>
```

Die Warnung verschwindet, und die Liste der Apps zeigt, wer für die App gebürgt hat. Um dies zurückzunehmen, klicken Sie auf **Withdraw Vouch** oder führen Sie `leapmux admin app unverify <client-id>` aus.

## Einer App erlauben, um erhöhte Berechtigung zu bitten {#let-an-app-ask-for-elevation}

Eine sicherheitsrelevante Aktion erfordert eine [erhöhte Berechtigung](/docs/security/authentication/#why-leapmux-asks-for-your-password-again): Eine Person bestätigt ihre Identität erneut in einem Browser. Standardmäßig kann eine neue App nicht darum bitten. Wenn eine vertrauenswürdige App dies benötigt, klicken Sie auf **Allow Step-Up** oder führen Sie diesen Befehl aus:

```bash
leapmux admin app allow-elevation <client-id>
```

{{< callout type="warning" >}}
Nachdem eine Person ihre Identität bestätigt hat, kann die App alle ihre Berechtigungen {{< duration elevation-window >}} lang für sicherheitsrelevante Aktionen verwenden. Jede Verwendung verlängert diese Zeit, auf insgesamt höchstens {{< duration elevation-cap >}}. Zusammen mit `account:write` schließt dies eine Änderung des Passworts ein.
{{< /callout >}}

**Refuse Step-Up** oder `leapmux admin app deny-elevation <client-id>` nimmt dies zurück. Damit endet auch eine laufende erhöhte Berechtigung mit der nächsten Anfrage der App.

## Eine App außer Betrieb nehmen oder löschen {#end-an-app}

- **Retire** beendet die Registrierung und macht alle Zugangsdaten, die zu ihr gehören, für jede Person auf dem Hub ungültig. Verwenden Sie dies, wenn Sie einer App nicht mehr vertrauen. Es erfordert keine erhöhte Berechtigung, Sie können es also sofort tun.

  ```bash
  leapmux admin app revoke <client-id>
  ```

- **Delete** entfernt eine Registrierung vollständig. Dies funktioniert nur als Befehl und nur bei einer App, die nie Zugangsdaten erhalten hat:

  ```bash
  leapmux admin app delete <client-id>
  ```

Die drei integrierten Apps können Sie nicht außer Betrieb nehmen, löschen oder bearbeiten: den Befehl `leapmux`, LeapMux Desktop und die App, zu der die Token aus `leapmux admin api-token issue` gehören. Sie können nur ändern, ob diese Apps um erhöhte Berechtigung bitten dürfen.

## Apps erlauben, sich selbst zu registrieren {#let-apps-register-themselves}

Manche Programme registrieren sich selbst beim Hub (RFC 7591). Dies ist deaktiviert, weil sonst jede Person, die den Hub erreicht, eine App mit einem vertrauenswürdig wirkenden Namen erstellen könnte. Wenn Sie es benötigen, aktivieren Sie es:

```bash
leapmux admin settings set open_app_registration true
```

Eine App, die sich selbst registriert, ist für alle sichtbar. Sie ist zunächst nicht verifiziert, sie kann nicht um eine `admin:`-Berechtigung bitten, und sie kann erst um erhöhte Berechtigung bitten, wenn ein Administrator dies erlaubt.

## Solo-Modus {#solo-mode}

Auch im Solo-Modus erhält eine App nur die Berechtigungen, die Sie erlauben. Ein Programm, das unter Ihrem Betriebssystemkonto auf demselben Computer läuft, benötigt jedoch keine Berechtigung. Es hat [vollen Zugriff](/docs/security/trust-model/#solo-mode).

## Verwandte Seiten {#related}

- Die Seite [OAuth-API](/docs/reference/oauth-api/) legt die Anfragen und Antworten fest.
- Die Seite [Anmeldung und erhöhte Berechtigung](/docs/security/authentication/) erklärt die Gültigkeitsdauern, und die Seite [Zugriff beenden](/docs/security/end-access/) zeigt, wie Sie Zugriffe beenden.
- Die Seite [`leapmux admin app`](/docs/reference/commands/admin/#leapmux-admin-app-register) führt jede Option auf.
