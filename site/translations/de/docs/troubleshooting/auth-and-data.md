---
title: "Probleme mit Anmeldung und Daten beheben"
description: "Hilfe bei abgelehntem Passwort, Passkey-Fehlern, gescheiterter Anmeldung über Anbieter, Apps ohne Zugriff, verlorenen Workspaces und Hub-Startfehlern."
type: docs
weight: 4
source_blob: 5d1cef14b6621d53266047d14f934d143535ac6a
---

Diese Seite hilft, wenn Sie sich nicht anmelden können, wenn eine App ihren Zugriff verliert oder wenn Daten fehlen. Für einige Lösungen benötigen Sie den Administrator des Hubs. Der Administrator führt Befehle mit `leapmux admin` auf einem beliebigen Computer aus, wie die Seite [Einen laufenden Hub verwalten](/docs/self-hosting/admin-cli/) zeigt.

## Der Hub lehnt mein Passwort ab {#the-hub-refuses-my-password}

Die Meldung lautet `invalid credentials`. Der Hub gibt nicht an, ob der Benutzername oder das Passwort falsch ist.

1. Prüfen Sie den Benutzernamen. Er enthält nur Kleinbuchstaben, Ziffern und Bindestriche. Wenn Sie sich immer mit einem Passkey oder über einen Anbieter angemeldet haben, hat Ihr Konto möglicherweise kein Passwort. Melden Sie sich auf dieselbe Weise an wie zuvor.
2. Wenn die Seite **Can't sign in?** zeigt, klicken Sie darauf, um den [Zugriff auf Ihr Konto](/docs/preferences/account/#recover-your-account) per E-Mail wiederherzustellen.
3. Andernfalls bitten Sie den Administrator um ein neues Passwort. Der Administrator führt `leapmux admin user reset-password <user>` aus. Dies meldet Sie überall ab und löscht Ihre Passkeys.

Wenn die Meldung `too many attempts` lautet, warten Sie so lange, wie in der Meldung angegeben.

Wenn sich kein Administrator anmelden kann, verwenden Sie [`leapmux recover reset-password`](/docs/self-hosting/recover/#reset-a-password) auf dem Computer, auf dem der Hub läuft. Sie müssen den Hub dafür nicht stoppen.

## Nach der Anmeldung erscheint die Anmeldeseite erneut {#after-i-sign-in-the-sign-in-page-appears-again}

Die Einstellung `secure_cookies` ist aktiviert, aber Sie haben den Hub mit `http://` geöffnet. Der Browser lehnt das Cookie ab. Öffnen Sie den Hub mit `https://`. Wenn der Hub kein HTTPS hat, richten Sie einen [Reverse-Proxy](/docs/self-hosting/reverse-proxy/) ein.

## LeapMux fordert mich auf, den ersten Administrator anzulegen {#leapmux-asks-me-to-create-the-first-administrator}

Die Seite „Welcome to LeapMux“ bedeutet, dass der Hub kein Konto hat.

- **Der Hub ist neu:** Füllen Sie das Formular aus. Dieses Konto ist der Administrator. Legen Sie es daher an, bevor andere Personen den Hub erreichen können.
- **Der Hub hatte bereits Konten:** Er wurde mit einem leeren Datenverzeichnis gestartet. Legen Sie kein Konto an. Siehe [Meine Workspaces und Konten sind nach einem Neustart verschwunden](#my-workspaces-and-accounts-are-gone-after-a-restart).

## Ich kann kein Konto anlegen {#i-cannot-create-an-account}

Auf der Anmeldeseite fehlt der Link **Sign Up**, oder die Seite meldet „Sign-up disabled“ (Registrierung deaktiviert). Die Registrierung ist standardmäßig deaktiviert. Der Administrator hat zwei Möglichkeiten:

- Ein Konto für Sie anlegen: `leapmux admin user create <username>`.
- Die Registrierung für alle öffnen: `leapmux admin settings set signup_enabled true`.

## LeapMux zeigt nur „Verify Your Email“ {#leapmux-shows-only-verify-your-email}

Der Hub versendet E-Mails. Deshalb müssen Sie Ihre Adresse bestätigen, bevor Sie LeapMux verwenden können.

1. Suchen Sie die E-Mail, auch im Spam-Ordner. Der Code gilt 30 Minuten lang und für 5 Versuche.
2. Geben Sie den Code ein, oder klicken Sie auf den Link in der E-Mail.
3. Wenn die E-Mail nicht ankommt, klicken Sie nach einer Minute auf **Resend Code**. Wenn sie weiterhin nicht ankommt, informieren Sie den Administrator. Möglicherweise sind die E-Mail-Einstellungen des Hubs falsch.

Der Administrator kann die Adresse auch selbst bestätigen: `leapmux admin user update <user> --email-verified true`.

## Die Passkey-Option fehlt oder ist deaktiviert {#the-passkey-option-is-missing-or-disabled}

| Was Sie sehen | Grund | Lösung |
| --- | --- | --- |
| **Passkey** ist deaktiviert, und der Hinweis dazu erwähnt eine sichere Seite | Die Adresse beginnt mit `http://`. | Öffnen Sie den Hub mit `https://` oder unter `http://localhost`. |
| **Passkey** fehlt, oder die Meldung lautet `origin is not allowed for passkey ceremonies` | Sie haben den Hub unter einer anderen Adresse geöffnet als der in `public_url`. | Öffnen Sie den Hub unter der eingestellten Adresse. Wenn die Einstellung falsch ist, korrigiert der Administrator sie: `leapmux admin settings set public_url https://hub.example.com`. |
| **Passkey** fehlt, und die Adresse ist eine IP-Adresse | Passkeys erfordern einen Hostnamen, und auch `127.0.0.1` ist eine IP-Adresse. | Geben Sie dem Hub einen Hostnamen. Auf Ihrem eigenen Computer verwenden Sie `http://localhost:<port>`. |
| **Passkey** fehlt in LeapMux Desktop | Die Desktop-App kann keine Passkeys verwenden. | Klicken Sie auf **Sign In with Your Browser**. |
| **Passkey** fehlt im Solo-Modus | Der Solo-Modus kennt nur ein Passwort. | Verwenden Sie das Passwort. |

## Mein Browser bietet meinen Passkey nicht an {#my-browser-does-not-offer-my-passkey}

Sie klicken auf **Sign In with Passkey**, aber Ihr Browser zeigt keinen Passkey für den Hub an, oder der Passkey Ihres Kontos fehlt.

- **Der Passkey befindet sich auf einem anderen Gerät.** Wählen Sie im Fenster Ihres Browsers ein anderes Gerät aus, zum Beispiel Ihr Smartphone oder Ihren Sicherheitsschlüssel.
- **Der Passkey wurde auf diesem Gerät oder Sicherheitsschlüssel erstellt.** Möglicherweise ist es ein Passkey, den der Browser erst nach der Eingabe eines Benutzernamens findet. LeapMux fragt aber nicht nach einem Benutzernamen. [Erstellen Sie den Passkey neu](#create-a-passkey-again).

Wenn Sie keine andere Möglichkeit haben, sich anzumelden, verwenden Sie **Can't sign in?** auf der Anmeldeseite, oder bitten Sie den Administrator, Ihr Passwort zurückzusetzen. Beides löscht Ihre Passkeys.

### Einen Passkey neu erstellen {#create-a-passkey-again}

1. Melden Sie sich auf andere Weise an, zum Beispiel mit Ihrem Passwort.
2. Öffnen Sie **Preferences → Account**. Klicken Sie unter **Passkeys** neben dem alten Passkey auf **Remove**. Wenn es Ihr einziger Passkey ist und Sie kein Passwort haben, fordert LeapMux Sie hier auf, ein neues Passwort festzulegen.
3. Klicken Sie auf **Add Passkey** und folgen Sie den Anweisungen Ihres Browsers.

Wenn Sie Schritt 2 überspringen, meldet LeapMux „This device or security key already has a passkey for your account“ (Dieses Gerät oder dieser Sicherheitsschlüssel hat bereits einen Passkey für Ihr Konto).

Wenn LeapMux „This device or security key cannot create the passkey“ meldet, kann das Gerät keinen Passkey speichern, oder es fragt nicht nach einer PIN, einem Fingerabdruck oder Ihrem Gesicht. Legen Sie eine PIN für den Sicherheitsschlüssel fest oder verwenden Sie ein anderes Gerät.

## Mein Passkey funktioniert nicht mehr {#my-passkey-does-not-work-any-more}

Wenn die Meldung `the Hub did not accept this passkey` lautet, versuchen Sie es zuerst noch einmal. Der Hub gibt Ihnen fünf Minuten Zeit, den Passkey auszuwählen. Wenn die Meldung erneut erscheint, hat Ihr Konto diesen Passkey nicht mehr. Löschen Sie ihn in der Passkey-Verwaltung Ihres Browsers oder Ihres Geräts, damit der Browser ihn nicht wieder anbietet.

Die Wiederherstellung des Kontos und das Zurücksetzen des Passworts durch einen Administrator löschen jeden Passkey. Melden Sie sich mit dem neuen Passwort an und [fügen Sie den Passkey erneut hinzu](/docs/preferences/account/#add-a-passkey).

Wenn Sie das Gerät mit Ihrem einzigen Passkey verloren haben, verwenden Sie **Can't sign in?** auf der Anmeldeseite, oder bitten Sie den Administrator, Ihr Passwort zurückzusetzen.

## Eine Anmeldung mit GitHub, Google oder einem anderen Anbieter schlägt fehl {#a-sign-in-with-github-google-or-another-provider-fails}

| Was Sie sehen | Lösung |
| --- | --- |
| Die Schaltfläche des Anbieters fehlt | Der Administrator prüft die Ausgabe von `leapmux admin idp list`. Möglicherweise ist der Anbieter deaktiviert, oder niemand hat ihn hinzugefügt. |
| `sign-up is disabled; no existing account linked to this identity` | Sie haben kein Konto, das zu dieser Identität gehört. Der Administrator [legt ein Konto an oder verknüpft eines](/docs/self-hosting/sign-in-providers/#if-something-goes-wrong). |
| `invalid or expired signup token` auf der Seite **Complete Sign Up** | Sie haben fünf Minuten Zeit, um einen Benutzernamen zu wählen. Beginnen Sie erneut auf der Anmeldeseite. |
| `a different browser started this sign-in` | Schließen Sie die Anmeldung in dem Browser ab, in dem Sie sie begonnen haben. |
| Eine Fehlerseite des Anbieters zur Weiterleitungsadresse | Der Administrator korrigiert [die Callback-Adresse](/docs/self-hosting/sign-in-providers/#the-provider-shows-an-error-about-the-redirect-address). |

Ein Neustart des Hubs beendet jede Anmeldung, die nicht abgeschlossen ist. Beginnen Sie erneut auf der Anmeldeseite.

## LeapMux verlangt immer wieder, dass ich meine Identität bestätige {#leapmux-asks-again-and-again-to-verify-my-identity}

LeapMux fragt vor einer sicherheitsrelevanten Aktion nach, und eine Antwort gilt {{< duration elevation-window >}} lang. Wenn LeapMux keine Antwort akzeptiert, hat Ihr Konto nichts, womit Sie Ihre Identität bestätigen können.

- **„This account has nothing to verify with yet“:** Dieses Konto hat noch keine Möglichkeit, Ihre Identität zu bestätigen. Melden Sie sich ab und wieder an. Öffnen Sie innerhalb von {{< duration fresh-authentication-window >}} **Preferences → Account** und legen Sie ein Passwort fest. Ihre E-Mail-Adresse muss bestätigt sein, oder Ihr Konto muss einen verknüpften Anbieter haben.
- **„Your passkey is the only thing this account can verify with“:** Ihr Passkey ist die einzige Möglichkeit zur Bestätigung, aber die Seite, die Sie geöffnet haben, kann keine Passkeys verwenden. Folgen Sie der Tabelle in [Die Passkey-Option fehlt oder ist deaktiviert](#the-passkey-option-is-missing-or-disabled). Ein verknüpfter Anbieter hilft nicht, solange Sie einen Passkey haben.

## `leapmux auth login` öffnet eine Seite, die nicht geladen wird {#leapmux-auth-login-opens-a-page-that-does-not-load}

Der Browser auf diesem Computer muss die Adresse erreichen, die Sie mit `--hub` angegeben haben. Öffnen Sie diese Adresse im Browser. Wenn sie auch dort nicht geladen wird, prüfen Sie die Adresse und Ihr VPN.

Wenn der Computer keinen Browser hat, melden Sie sich mit einem Code an. Sie geben den Code in einem Browser auf einem anderen Gerät ein:

```bash
leapmux auth login --hub https://hub.example.com --device-code
```

Wenn die ausgegebene Adresse der Codeseite falsch ist, zum Beispiel `http://localhost:4327/oauth/device`, kennt der Hub seine öffentliche Adresse nicht. Der Administrator korrigiert sie. Das hilft auch anderen Apps, die den Hub nicht finden können:

```bash
leapmux admin settings set public_url https://hub.example.com
```

## Eine App oder ein Befehl hat keine Berechtigung {#an-app-or-a-command-has-no-permission}

Die Meldung lautet `this app was not granted the ... permission` oder `permission_denied`.

**Für den Befehl `leapmux`** melden Sie sich erneut an und geben jede Berechtigung an, die Sie benötigen. Die neue Anmeldung ersetzt die alte. Geben Sie daher auch die Berechtigungen an, die Sie bereits hatten. `leapmux auth status` zeigt sie an.

```bash
leapmux auth login --hub <url> --scope "<permissions>"
```

**Für eine andere App** sehen Sie sich deren Berechtigungen unter **Preferences → Apps → Connected apps** an. Starten Sie dann die Anmeldung der App erneut und erteilen Sie die fehlende Berechtigung.

- Eine Berechtigung, die mit `admin:` beginnt, bewirkt bei einem Konto ohne Administratorrechte nichts.
- `the application owner disabled identity verification for this credential` bedeutet, dass diese App keine sicherheitsrelevanten Aktionen ausführen darf. Der Eigentümer der App kann [dies erlauben](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation). Bei einer Hub-weiten App ist das ein Administrator.
- `this credential cannot verify your identity` bedeutet, dass eine App, ein Token für ein Skript oder ein Tab diese Aktion nicht ausführen darf. Führen Sie die Aktion in Ihrem Browser aus oder nach `leapmux auth login` in einem Terminal außerhalb von LeapMux.
- Ein Befehl in einem Tab in LeapMux [hat weniger Berechtigungen](/docs/cli/inside-a-tab/) als derselbe Befehl in Ihrem eigenen Terminal.

## Eine App hat ihren Zugriff verloren (`invalid_grant`) {#an-app-lost-its-access-invalid_grant}

Erlauben Sie der App den Zugriff erneut. Der Text nach `invalid_grant` nennt Ihnen den Grund:

| Text | Grund |
| --- | --- |
| `token revoked` | Jemand hat die App getrennt, ein Administrator hat sie außer Betrieb genommen, das Passwort des Kontos hat sich geändert, oder die App hat ihren Zugriff {{< duration refresh-token >}} lang nicht erneuert. |
| `refresh reuse detected; token revoked` | Zwei Programme haben dieselben Zugangsdaten verwendet, zum Beispiel eine kopierte Datei mit Zugangsdaten. Wenn Sie die Datei nicht kopiert haben, hat es jemand anderes getan. Verwenden Sie für jeden Computer eine eigene Anmeldung. |
| `this credential reached its maximum lifetime` | Der Zugriff ist {{< duration absolute-cap >}} alt. |
| `code expired or already consumed` | Die Anmeldung hat länger als {{< duration authorization-code-ttl >}} gedauert, oder ein Programm hat den Code zweimal verwendet. |

## Eine App kann sich nicht selbst registrieren (`403`) {#an-app-cannot-register-itself-403}

`/oauth/register` antwortet mit `403`, weil der Hub nicht zulässt, dass Programme sich selbst registrieren. [Registrieren Sie die App selbst](/docs/preferences/account/#register-your-own-app), oder bitten Sie den Administrator, [dies zu erlauben](/docs/self-hosting/app-authorization/#let-apps-register-themselves).

## Meine Workspaces und Konten sind nach einem Neustart verschwunden {#my-workspaces-and-accounts-are-gone-after-a-restart}

Der Hub wurde mit einem anderen Datenverzeichnis gestartet, oder ein Container hat seine Daten verloren. Oft sind die alten Daten noch vorhanden.

1. Stoppen Sie den Hub und legen Sie im leeren Hub keine Konten an.
2. Ermitteln Sie das Datenverzeichnis, das der Hub jetzt verwendet. `leapmux daemon hub status` gibt Befehle aus, die das Verzeichnis nach `--data-dir` enthalten. Bei einem Container zeigt `docker inspect <container>` die Volumes.
3. Starten Sie den Hub wieder mit dem alten Verzeichnis: mit demselben `--data-dir`, derselben Konfigurationsdatei oder demselben Volume.

Ein Container behält seine Daten nur auf einem Volume. Die Seite [In einem Container ausführen](/docs/self-hosting/containers/) zeigt, welche Pfade ein Volume benötigen. Unterhaltungen und Terminals liegen auf dem Worker. Daher benötigt auch ein Worker in einem Container ein Volume.

## Der Hub startet nach einer Wiederherstellung nicht {#the-hub-does-not-start-after-a-restore}

Das Log des Hubs zeigt den Grund:

- `encryption key file ... is missing, but the database already contains encrypted data`: Die Datei `encryption.key` liegt nicht an ihrem Platz.
- `verify keyring: ...`: Die Datei `encryption.key` gehört nicht zu dieser Datenbank.
- `another Hub is already running`: Die Sicherung ist weniger als 30 Sekunden alt. Warten Sie und starten Sie den Hub erneut.

Stellen Sie bei den ersten beiden Meldungen die richtige Schlüsseldatei wieder her. Der Hub hat die verschlüsselten Daten nicht geändert.

1. Nehmen Sie `encryption.key` aus derselben Sicherung wie die Datenbank.
2. Legen Sie die Datei in das Datenverzeichnis des Hubs oder an den Pfad in `encryption_key_path`. Im Solo-Modus ist das Datenverzeichnis des Hubs der Ordner `hub/` im Datenverzeichnis von LeapMux.
3. Starten Sie den Hub.

**Wenn keine Kopie des Schlüssels vorhanden ist,** kann niemand die verschlüsselten Daten in dieser Datenbank lesen, und der Hub startet mit ihr nicht. Verschieben Sie die alte Datenbank an einen anderen Ort und starten Sie den Hub mit einer leeren Datenbank. Legen Sie die Konten erneut an. Stoppen Sie jeden Worker, löschen Sie `credentials.json` in seinem Datenverzeichnis und [registrieren Sie ihn erneut](/docs/machines/outbound-worker/). Die alten Workspaces und Tabs kommen nicht zurück, ebenso wenig das gemeinsame Gedächtnis der alten Konten. Ein Benutzer, der [eine exportierte Datei des Gedächtnisses](/docs/workspace/shared-memory/#keep-a-backup) hat, kann sie importieren.

## Der lokale Browser- oder App-Speicher ist beschädigt {#local-browser-or-app-storage-is-corrupted}

Wenn der lokale IndexedDB-Speicher beschädigt ist, werden Einstellungen für dieses Gerät, Entwürfe oder zwischengespeicherte Inhalte möglicherweise nicht mehr geladen. Ihre Workspaces auf dem Hub, laufende Agents und Terminals bleiben erhalten.

Beim Zurücksetzen werden rein lokale Daten für alle Konten in diesem Browser oder in LeapMux Desktop gelöscht, darunter nicht gesendete Nachrichtenentwürfe, Tab-Entwürfe, der Verlauf geschlossener Tabs, abweichende Einstellungen für dieses Gerät, das Layout der Seitenleiste sowie Worker-übergreifende Nutzungszuordnungen. Auch der Titel eines neuen Workspaces geht verloren, wenn ihn noch kein Worker gespeichert hat. Die anderen Titel liest LeapMux erneut von Ihren Workern.

1. Klicken Sie auf die Schaltfläche **Menu** (☰) und wählen Sie **Troubleshooting…** (unter macOS können Sie in LeapMux Desktop auch **LeapMux Desktop → Troubleshooting…** öffnen).
2. Lassen Sie **Also delete trusted Worker keys** deaktiviert, es sei denn, der Speicher für vertrauenswürdige Worker-Schlüssel selbst ist beschädigt. Wenn Sie das Kontrollkästchen aktivieren, löscht LeapMux alle vertrauenswürdigen Worker-Schlüssel und vertraut jedem Worker beim ersten Kontakt erneut.
3. Klicken Sie auf **Reset Local Storage** und klicken Sie zur Bestätigung erneut darauf.

LeapMux löscht seine lokalen IndexedDB-Datenbanken und lädt das Fenster neu. Wenn ein anderer Tab oder ein anderes Fenster das Löschen blockiert, schließen Sie die übrigen LeapMux-Tabs und versuchen Sie es erneut.

## Verwandte Seiten {#related}

- Die Seite [Konto und verbundene Apps](/docs/preferences/account/) zeigt den normalen Weg für jede dieser Aufgaben.
- Die Befehle der Seite [Zugriff wiederherstellen](/docs/self-hosting/recover/) funktionieren ohne Anmeldung.
- Die Seite [Verschlüsselung und Daten](/docs/security/encryption-and-data/) erklärt `encryption.key`.
- Die Seite [Fehlerbehebung](/docs/troubleshooting/) enthält die anderen Symptome und zeigt, wie Sie ein Problem melden.
