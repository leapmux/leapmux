---
title: "Konto und verbundene Apps"
description: "Bei LeapMux anmelden, einen Passkey hinzufügen, Passwort oder E-Mail-Adresse ändern, ein Konto wiederherstellen und den Zugriff von Apps steuern."
type: docs
weight: 3
source_blob: 168a53db1ab5161761d7547e29bb7e4a33cd7c94
---

Diese Seite zeigt, wie Sie sich anmelden, wie Sie Ihr Konto schützen und wiederherstellen und wie Sie festlegen, welche Apps es verwenden dürfen.

Ein Konto ist privat. Niemand sonst kann Ihre Workspaces, Agents oder Terminals öffnen, und Sie können sie nicht für ein anderes Konto freigeben.

## Welches Konto Sie verwenden {#which-account-you-use}

| So führen Sie LeapMux aus | Ihr Konto | Anmeldung |
| --- | --- | --- |
| LeapMux Desktop im Solo-Modus | `solo`, das von Anfang an vorhanden ist | Sie melden sich nicht an. |
| Ein Browser mit `leapmux up` | `solo`, das von Anfang an vorhanden ist | Sie legen das Passwort beim ersten Besuch fest. |
| Ein Hub, den jemand für ein Team betreibt | Ihr eigenes Konto | Sie verwenden ein Passwort, einen Passkey oder einen Anbieter wie GitHub. |

Ein Hub ist der Server, der Ihre Browser mit Ihren Rechnern verbindet.

Im Solo-Modus zeigt **Preferences → Account** nur **Password**, **Recovery Key** und **Sessions**. Die Abschnitte dieser Seite über E-Mail, Passkeys und die Wiederherstellung eines Kontos gelten für einen Hub für ein Team. Wenn Sie das Passwort des Kontos `solo` vergessen haben, siehe [Zugriff wiederherstellen](/docs/self-hosting/recover/).

## Anmelden {#sign-in}

{{< screenshot src="login-page" alt="Die Anmeldeseite mit der Auswahl zwischen Password und Passkey, dem Feld Username, dem Feld Password und der Schaltfläche zum Anmelden" caption="Die Anmeldeseite eines Hubs." >}}

1. Öffnen Sie die Adresse Ihres Hubs.
2. Wählen Sie **Password** oder **Passkey** aus. Wenn Ihr Hub einen Anbieter wie GitHub oder Google zur Auswahl stellt, können Sie stattdessen dessen Schaltfläche oben auf der Seite verwenden.
3. Wenn Sie ein Passwort verwenden, geben Sie Ihren Benutzernamen und Ihr Passwort ein und klicken Sie auf **Sign In**. Wenn Sie einen Passkey verwenden, klicken Sie auf **Sign In with Passkey** und wählen Sie den Passkey in Ihrem Browser aus. Einen Benutzernamen benötigen Sie dafür nicht, weil ein Passkey zu einem einzigen Konto gehört.

Klicken Sie in LeapMux Desktop auf **Sign In with Your Browser**. Ihr Webbrowser öffnet sich für die Anmeldung, und danach kehren Sie zur App zurück.

Sie bleiben angemeldet, solange Sie LeapMux mindestens einmal in 7 Tagen verwenden. Der Administrator des Hubs kann diese Dauer ändern. Sie können auch [ein anderes Gerät abmelden](#sign-out-another-device).

Um sich abzumelden, klicken Sie auf die Schaltfläche **Menu** (☰) und wählen Sie **Log Out…** aus. LeapMux fragt, ob es auch [Ihre Daten aus diesem Browser löschen](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out) soll. Das ist auf einem gemeinsam genutzten Computer nützlich. Eine nicht gesendete Nachricht existiert nur in diesem Browser. Beim Löschen geht sie deshalb verloren.

### Ein Konto erstellen {#create-an-account}

Der Link **Sign Up** erscheint nur dann auf der Anmeldeseite, wenn der Administrator es erlaubt. Bitten Sie andernfalls den Administrator um ein Konto.

- **Username:** 1 bis 32 Zeichen. Verwenden Sie `a` bis `z`, `0` bis `9` und dazwischen einzelne Bindestriche. Die Namen `solo` und `admin` sind reserviert.
- **Password:** 8 bis 128 Zeichen. Leerzeichen sind erlaubt, deshalb eignet sich ein Satz gut. Buchstaben außerhalb von ASCII, zum Beispiel `é`, sind nicht erlaubt.

Wenn der Hub E-Mails senden kann, sendet er Ihnen einen Code aus 6 Zeichen. Geben Sie den Code ein oder klicken Sie auf den Link in der E-Mail. Bis dahin können Sie LeapMux nicht verwenden. Der Code gilt 30 Minuten lang und erlaubt 5 Fehlversuche. Um einen neuen zu erhalten, klicken Sie nach einer Minute auf **Resend Code**.

## Einen Passkey hinzufügen {#add-a-passkey}

Mit einem Passkey melden Sie sich mit Ihrem Fingerabdruck, Ihrem Gesicht oder einem Sicherheitsschlüssel statt mit einem Passwort an.

1. Öffnen Sie **Preferences → Account** in Ihrem Webbrowser.
2. Klicken Sie unter **Passkeys** auf **Add Passkey**.
3. Geben Sie dem Passkey einen Namen, zum Beispiel `Work laptop`, und klicken Sie auf **Continue**.
4. Folgen Sie den Anweisungen Ihres Browsers. Der neue Passkey erscheint dann in der Liste.

Bei der Anmeldung zeigt Ihr Browser neben jedem Passkey den Benutzernamen an. Wenn Ihr Browser Ihren Passkey nicht anbietet, siehe [Mein Browser bietet meinen Passkey nicht an](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey).

Passkeys funktionieren nur in einem Webbrowser und nur, wenn die Adresse des Hubs einen Hostnamen enthält und HTTPS verwendet. Mit einer Adresse wie `https://192.168.1.20` können Sie keine Passkeys verwenden, mit `http://localhost` dagegen schon. Klicken Sie in LeapMux Desktop auf **Open in Browser**, um in Ihrem Browser fortzufahren.

**Disable Passkey Sign-In** entfernt alle Ihre Passkeys. Wenn Sie Ihren letzten Passkey entfernen und kein Passwort haben, fordert LeapMux Sie auf, zuerst ein Passwort festzulegen.

## Passwort, E-Mail-Adresse oder Namen ändern {#change-your-password-email-or-name}

{{< screenshot src="preferences-account" alt="Die Kategorie Account in Preferences. Ein Hinweis oben besagt, dass die Sitzung bestätigt ist, und hat eine Schaltfläche End Now. Darunter stehen die Abschnitte Profile und Email." caption="Preferences → Account auf einem Hub mit Anmeldung." >}}

Öffnen Sie **Preferences → Account**.

- **Profile:** Ändern Sie Ihren Benutzernamen oder Ihren Anzeigenamen und klicken Sie auf **Save Profile**.
- **Email:** Geben Sie die neue Adresse ein und klicken Sie auf **Change Email**. Wenn der Hub E-Mails senden kann, bleibt Ihre alte Adresse bestehen, bis Sie die neue bestätigen. Die Adresse eines Administrators ändert sich sofort. [Bestätigen Sie die neue Adresse](#confirm-your-email-address) deshalb anschließend.
- **Password:** Geben Sie das neue Passwort ein und klicken Sie auf **Change Password**. Wenn Ihr Konto noch kein Passwort hat, heißt die Schaltfläche **Set Password**. Dieser Browser bleibt angemeldet. Alle Ihre anderen Browser und Desktop-Apps werden abgemeldet, und jede verbundene App muss erneut Zugriff anfordern.
- **Linked accounts:** Hier sehen Sie die Anbieter, mit denen Sie sich anmelden. Klicken Sie auf **Unlink**, um einen davon zu entfernen. Ihre einzige Anmeldemöglichkeit können Sie nicht entfernen. Legen Sie deshalb zuerst ein Passwort fest. Einen Anbieter hinzufügen können Sie hier nicht.

LeapMux fordert Sie vor einer sicherheitsrelevanten Änderung auf, Ihre Identität zu bestätigen. Danach fragt es {{< duration elevation-window >}} lang nicht erneut. Klicken Sie oben auf der Seite auf **End Now**, um diesen Zeitraum vorzeitig zu beenden, zum Beispiel auf einem gemeinsam genutzten Computer. Die genauen Regeln beschreibt die Seite [Anmeldung und erhöhte Berechtigung](/docs/security/authentication/).

### Ihre E-Mail-Adresse bestätigen {#confirm-your-email-address}

Sie können Ihr Konto nur über eine bestätigte Adresse wiederherstellen. **Preferences → Account** zeigt neben Ihrer Adresse `verified` oder `unverified`. Wenn dort `unverified` steht und der Hub E-Mails senden kann, bestätigen Sie die Adresse:

1. Klicken Sie in LeapMux Desktop unter der Adresse auf **Open in Browser**. In einem Webbrowser fahren Sie mit Schritt 2 fort.
2. Klicken Sie auf **Resend Code**. Der Hub sendet einen Code an die Adresse.
3. Wenn Sie **Enter the Code** sehen, klicken Sie darauf. Geben Sie dann den Code ein und klicken Sie auf **Verify**.

## Ihren Recovery Key speichern {#save-your-recovery-key}

Ihre Geräte verschlüsseln die Titel Ihrer Workspaces, und der Hub speichert nur die verschlüsselten Titel. Wenn Sie sich auf einem neuen Gerät anmelden, erhält dieses Gerät von einem Ihrer Worker den Titelschlüssel, mit dem sich die Titel entschlüsseln lassen. Der Recovery Key (Wiederherstellungsschlüssel) ist eine Kopie des Titelschlüssels für den Fall, dass kein Worker verfügbar ist.

1. Öffnen Sie **Preferences → Account**.
2. Klicken Sie unter **Recovery Key** auf **Download Recovery Key**. Ihr Browser speichert die Datei `leapmux-recovery-key.txt`.
3. Bewahren Sie die Datei an einem sicheren Ort auf, zum Beispiel in einem Passwortmanager. LeapMux kann sie nicht wiederherstellen.

Mit dem Recovery Key lassen sich nur die Titel entschlüsseln. Er ist kein Passwort, daher kann sich niemand damit anmelden. Auch [Ihr Konto wiederherstellen](#recover-your-account) können Sie damit nicht. Wer jedoch die Datei und die Daten des Hubs hat, kann Ihre Titel lesen.

**Download Recovery Key** ist deaktiviert, bis Ihr Konto einen Workspace hat. Auch auf einem Gerät, das den aktuellen Titelschlüssel nicht hat, ist die Schaltfläche deaktiviert.

Wenn Sie einen Worker entfernen und ein weiterer übrig bleibt, erstellt eines Ihrer Geräte einen [neuen Titelschlüssel](/docs/self-hosting/managing-workers/#remove-a-worker), damit der entfernte Worker neue Titel nicht lesen kann. Der Browser, mit dem Sie den Recovery Key heruntergeladen haben, zeigt dann einen Hinweis über den Schaltflächen. Laden Sie den Recovery Key noch einmal herunter und löschen Sie die alte Datei.

### Ein Gerät kann die Titel nicht lesen {#a-device-cannot-read-the-titles}

Wenn einem Gerät der Titelschlüssel fehlt, zeigt die Seitenleiste **Locked workspace** (gesperrter Workspace) anstelle eines Titels und einen Hinweis über der Liste. Sie können diese Workspaces trotzdem öffnen und ihre Tabs verwenden. Einen Workspace erstellen oder umbenennen können Sie auf diesem Gerät nicht.

- **Starten Sie einen Ihrer Worker.** Das Gerät erhält den Titelschlüssel von ihm, und die Titel erscheinen.
- **Es lässt sich kein Worker starten:** Klicken Sie in dem Hinweis auf **Import Recovery Key…**. Kopieren Sie die ganze Zeile aus Ihrer Datei in das Feld und klicken Sie auf **Import**.
- **Sie haben auch den Recovery Key verloren:** Klicken Sie auf **Start Over…**. LeapMux erstellt einen neuen Titelschlüssel, und Sie können wieder Workspaces erstellen und umbenennen.

{{< callout type="warning" >}}
Nach **Start Over** können Sie die Titel Ihrer bestehenden Workspaces nicht mehr lesen, es sei denn, ein Worker, der den alten Titelschlüssel noch hat, verbindet sich wieder. Die Workspaces und ihre Tabs bleiben erhalten, und Sie können die Workspaces umbenennen.
{{< /callout >}}

Der Hinweis kann auch besagen, dass Ihr Gerät einen älteren Schlüssel hat. Dann hat ein anderes Gerät einen neuen Titelschlüssel erstellt, zum Beispiel nachdem Sie einen Worker entfernt haben, oder Sie haben einen alten Recovery Key importiert. Starten Sie einen Worker oder importieren Sie Ihren aktuellen Recovery Key.

Auf der Befehlszeile schreibt `leapmux workspace recovery-key export --output <file>` den Recovery Key in eine Datei, und `leapmux workspace recovery-key import <file>` liest ihn ein. `leapmux workspace recovery-key start-over --yes` bewirkt dasselbe wie **Start Over…**.

## Ein anderes Gerät abmelden {#sign-out-another-device}

Öffnen Sie **Preferences → Account**. **Sessions** zeigt jeden Browser und jede Installation von LeapMux Desktop, die mit Ihrem Konto angemeldet ist. Zu jedem Eintrag sehen Sie, wann die Sitzung zuletzt verwendet wurde, wann und von welcher Adresse aus die Anmeldung erfolgte und wann die Sitzung ohne weitere Verwendung endet. Die Markierung **This session** zeigt die Sitzung, die Sie gerade verwenden.

- **Sign Out** beendet eine Sitzung.
- **Sign Out All Others** beendet jede Sitzung außer Ihrer eigenen. Ihre verbundenen Apps behalten ihren Zugriff.

Nach Ihrer Bestätigung endet die Sitzung sofort. LeapMux fragt hier nicht nach Ihrem Passwort. Agents auf Ihren anderen Rechnern laufen weiter. Auf der Befehlszeile zeigt `leapmux auth sessions` die Liste, und `leapmux auth revoke-session <session>` beendet eine Sitzung.

Wer Ihr Passwort oder auf diesem Gerät einen Passkey hat, kann sich wieder anmelden. Wenn ein Gerät gestohlen wurde, folgen Sie den Schritten auf der Seite [Zugriff beenden](/docs/security/end-access/).

Im Solo-Modus zeigt die Liste die Browser und Smartphones, die sich über das Netzwerk angemeldet haben. LeapMux Desktop auf demselben Computer steht nicht in der Liste, weil es keine Anmeldung benötigt.

## Ihr Konto wiederherstellen {#recover-your-account}

Sie können Ihr Konto wiederherstellen, wenn Sie Ihr Passwort, Ihren Passkey oder den Zugang zu Ihrem Anbieter verloren haben. Der Hub muss E-Mails senden können, und Ihr Konto benötigt eine Adresse mit der Markierung `verified` in **Preferences → Account**. Wenn die Markierung `unverified` lautet, [bestätigen Sie die Adresse](#confirm-your-email-address) jetzt.

{{< callout type="warning" >}}
Eine Wiederherstellung entfernt alle Ihre Passkeys, meldet alle Ihre Browser ab und beendet den Zugriff jeder verbundenen App. Wenn Sie statt eines neuen Passworts einen neuen Passkey wählen, entfernt sie auch Ihr altes Passwort. Verknüpfte Anbieter bleiben erhalten.
{{< /callout >}}

1. Klicken Sie auf der Anmeldeseite auf **Can't sign in?**.
2. Geben Sie Ihre E-Mail-Adresse oder Ihren Benutzernamen ein und klicken Sie auf **Send Recovery Link**.
3. Öffnen Sie den Link in der E-Mail innerhalb einer Stunde. Der Link funktioniert nur einmal.
4. Legen Sie ein neues Passwort fest oder fügen Sie einen neuen Passkey hinzu.

Die Seite zeigt auch dann dieselbe Meldung, wenn es kein passendes Konto gibt. Prüfen Sie daher die Schreibweise, wenn keine E-Mail ankommt. Wenn der Link **Can't sign in?** nicht vorhanden ist oder Ihre Adresse nicht bestätigt ist, bitten Sie den Administrator, Ihr Passwort zurückzusetzen.

## Verbundene Apps {#connected-apps}

Eine verbundene App ist ein Programm, das Ihr Konto ohne Ihr Passwort verwenden kann, zum Beispiel der Befehl `leapmux` nach `leapmux auth login`. Eine App erhält nur die Berechtigungen, die Sie erlauben, auch im Solo-Modus. LeapMux Desktop ist keine verbundene App, weil es sich wie ein Browser anmeldet.

### Entscheiden, ob Sie einer App den Zugriff erlauben {#decide-whether-to-allow-an-app}

{{< screenshot src="oauth-consent" alt="Die Seite Authorize an unverified app? für eine App mit dem Namen Deploy Bot. Sie zeigt eine rote Warnung, das Konto, die Adresse, zu der die App zurückkehrt, und eine Liste von Berechtigungen mit Häkchen. Die Schaltflächen sind Deny und Allow." caption="Die markierten Berechtigungen fordert die App an." >}}

Wenn ein Programm Zugriff anfordert, zeigt Ihr Hub diese Seite im Browser. Prüfen Sie drei Dinge, bevor Sie auf **Allow** klicken. Wenn das Programm Ihnen einen Code zum Eingeben gibt, hat die Seite den Titel „Authorize an app“, und die Schaltfläche heißt **Authorize**.

1. **Haben Sie das selbst gestartet?** Wenn nicht, klicken Sie auf **Deny**. Der Titel „Authorize an unverified app?“ bedeutet, dass kein Administrator die App geprüft hat.
2. **Ist es Ihr Konto?** Prüfen Sie auch, ob Sie die Adresse kennen, zu der die App zurückkehrt.
3. **Benötigt die App diese Berechtigungen?** Die Berechtigungen in dieser Tabelle geben einer App die Kontrolle über Ihre Rechner.

| Berechtigung | Was die App tun kann |
| --- | --- |
| `terminal:write` | Terminals öffnen und jeden beliebigen Befehl ausführen. Schließt `terminal:read` und `worker:exec` ein. |
| `worker:exec` | Jedes beliebige Programm ohne Terminal ausführen. |
| `agent:write` | Prompts an Ihre Agents senden und deren Genehmigungsanfragen beantworten. Ein Agent kann dann Befehle für die App ausführen. |
| `file:write` | Dateien erstellen und ersetzen. Schließt `file:read` ein. |
| `browser:write` | Aktionen in Ihren Browser-Tabs ausführen und die Kontrolle über diese Tabs übernehmen. |
| `tunnel:open` | Jeden Dienst im Netzwerk Ihres Rechners erreichen. |

Eine App mit `account:write` kann Ihr Profil und Ihre Kontoeinstellungen ändern. Sie kann auch Ihr Passwort ändern, aber nur, wenn Sie das im Browser bestätigen. Siehe [Was eine App nie tun kann](/docs/security/authentication/#what-an-app-can-never-do).

Die Berechtigungen, die mit `admin:` beginnen, geben die Kontrolle über den ganzen Hub. Nur ein Administrator kann sie erlauben.

Wenn Ihre E-Mail-Adresse bestätigt ist, sendet Ihnen der Hub jedes Mal eine E-Mail, wenn eine App Zugriff erhält.

### Den Zugriff einer App beenden {#end-the-access-of-an-app}

Öffnen Sie **Preferences → Apps**. **Connected apps** zeigt jede App und darunter die Rechner, auf denen die App läuft. Zu jedem Rechner sehen Sie einen Namen, die Berechtigungen, die letzte Verwendung und das Datum, an dem Sie den Rechner hinzugefügt haben. Der Befehl `leapmux` verwendet das Betriebssystem als Namen, es sei denn, Sie haben `leapmux auth login` mit `--device-name` ausgeführt. Wenn zwei Rechner denselben Namen haben, unterscheiden Sie die beiden am Datum.

- **Revoke** beendet den Zugriff, den die App von einem bestimmten Rechner aus hat. Auf Ihren anderen Rechnern funktioniert die App weiterhin.
- **Disconnect** beendet den Zugriff, den die App von allen Rechnern aus hat.

Ein Dialog fragt, ob Sie sicher sind, und danach endet der Zugriff sofort. LeapMux fragt hier nicht nach Ihrem Passwort. `leapmux auth credentials` zeigt dieselbe Liste in einem Terminal.

Wenn Sie ein Gerät verloren haben, genügt das nicht, denn dessen Browser [bleibt angemeldet](#sign-out-another-device). Die Schritte für ein gestohlenes Gerät beschreibt die Seite [Zugriff beenden](/docs/security/end-access/).

### Eine eigene App registrieren {#register-your-own-app}

Sie registrieren eine App, wenn Sie ein Programm schreiben, das andere Personen um Zugriff auf ihr LeapMux-Konto bittet. Ein eigenes Skript benötigt keine Registrierung: Verwenden Sie dafür den Befehl `leapmux`.

{{< screenshot src="preferences-apps" alt="Die Kategorie Apps in Preferences mit einer leeren Liste verbundener Apps und drei integrierten Apps mit ihren Berechtigungen unter App registrations" caption="Preferences → Apps, wie ein Administrator es sieht." >}}

1. Öffnen Sie **Preferences → Apps**.
2. Klicken Sie unter **App registrations** auf **Register an App**.
3. Geben Sie einen Namen ein, die genauen Adressen, zu denen die App zurückkehren darf, und die Berechtigungen, die sie anfordern darf. Wenn eine Berechtigung eine andere einschließt, wählt das Formular beide aus.
4. Wählen Sie den Typ der App aus. **Public** ist für ein Programm, das andere Personen installieren. **Confidential** ist für einen Server, der ein Secret sicher aufbewahren kann.
5. Klicken Sie auf **Register**. Kopieren Sie bei einer Confidential-App jetzt das Secret. Der Hub kann es nicht noch einmal anzeigen.

Nur Sie können die App sehen und verwenden. Ein Administrator kann eine App für alle Personen auf dem Hub registrieren.

Die Berechtigungen können Sie später bearbeiten. LeapMux entzieht eine entfernte Berechtigung sofort und fragt jeden Benutzer erneut, bevor es eine neue erteilt. **Retire** nimmt die App außer Betrieb und beendet jeden Zugriff, den sie hat.

Wie es mit dem ersten Aufruf des Hubs weitergeht, beschreibt die Seite [Eine App für LeapMux entwickeln](/docs/guides/build-an-app/).

## Verwandte Seiten {#related}

- Die Seite [Die Befehlszeile verwenden](/docs/cli/cli-guide/) zeigt, wie Sie sich von einem Terminal aus anmelden.
- Die Seite [Anmeldung und erhöhte Berechtigung](/docs/security/authentication/) erklärt, wie lange eine Anmeldung gilt.
- Die Seite [App-Autorisierung](/docs/self-hosting/app-authorization/) erklärt Administratoren die Regeln für Apps.
