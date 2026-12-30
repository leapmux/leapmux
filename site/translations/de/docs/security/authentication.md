---
title: "Anmeldung und erhöhte Berechtigung"
description: "Wer sich an einem LeapMux-Hub anmelden kann, warum er erneut nach Ihrem Passwort fragt, welche Zugangsdaten in Ihrem Namen handeln und wie lange sie gelten."
type: docs
weight: 2
source_blob: 15b66a04c1edbcd1b31623d9c00368a50625f69c
---

Diese Seite beantwortet drei Fragen: Wer kann sich anmelden? Warum fragt LeapMux manchmal erneut nach Ihrem Passwort? Und was kann in Ihrem Namen handeln, und wie lange?

Wurde ein Gerät gestohlen? Lesen Sie die Seite [Zugriff beenden](/docs/security/end-access/).

## Wer sich anmelden kann {#who-can-sign-in}

| So läuft LeapMux | Wer Zugriff hat |
| --- | --- |
| Solo-Modus | Ein einziges Konto mit dem Namen `solo`. Programme Ihres Betriebssystemkontos benötigen keine Anmeldung. Ein Webbrowser benötigt das Passwort. Siehe [Solo-Modus](/docs/security/trust-model/#solo-mode). |
| Ein Hub für mehrere Personen | Alle Personen, die ein Konto haben. |

Auf einem neuen Hub erstellt der erste Besucher das erste Konto, und dieses Konto ist der Administrator. [Erstellen Sie den Administrator](/docs/self-hosting/recover/#create-the-first-administrator) daher, bevor andere Personen den Hub erreichen können. Danach ist die Registrierung geschlossen. Ein Administrator [erstellt jedes weitere Konto](/docs/self-hosting/admin-cli/#create-an-account) oder öffnet die Registrierung für alle.

Für die Anmeldung gibt es diese Möglichkeiten:

- **Ein Passwort:** 8 bis 128 druckbare ASCII-Zeichen.
- **Ein Passkey:** Er funktioniert in einem Webbrowser, und zwar unter der Adresse in `public_url`. Diese Adresse benötigt einen Domainnamen und HTTPS. Ein Hub ohne `public_url` akzeptiert Passkeys nur unter `http://localhost`. In LeapMux Desktop und im Solo-Modus funktionieren Passkeys nicht.
- **Ein Anmeldeanbieter** wie GitHub oder Ihr Firmenkonto. Ein Administrator [fügt den Anbieter hinzu](/docs/self-hosting/sign-in-providers/).

Wenn der Hub E-Mails senden kann, müssen neue Benutzer ihre E-Mail-Adresse bestätigen, bevor das Konto funktioniert. Administratoren sind davon ausgenommen.

Eine Anmeldung endet, wenn sie 7 Tage lang nicht verwendet wird. Die Einstellung `session_duration_seconds` ändert diese Dauer.

## Warum LeapMux erneut nach Ihrem Passwort fragt {#why-leapmux-asks-for-your-password-again}

Vor einer sicherheitsrelevanten Aktion müssen Sie Ihre Identität erneut nachweisen, obwohl Sie angemeldet sind. Mit diesem Nachweis erhalten Sie für begrenzte Zeit eine **erhöhte Berechtigung** (Elevation). Diese zusätzliche Prüfung begrenzt, was jemand mit Ihrem geöffneten Browser oder mit einer Kopie Ihres Sitzungs-Cookies tun kann. Ohne Nachweis kann diese Person weder Ihr Passwort ändern noch den Hub verwalten. Ihre Agents, Terminals und Dateien kann sie aber trotzdem verwenden.

Ein Nachweis gilt **{{< duration elevation-window >}}** lang. Jede sicherheitsrelevante Aktion verlängert diese Zeit, aber nie über {{< duration elevation-cap >}} nach dem Nachweis hinaus. Eine Anmeldung mit einem Passwort oder einem Passkey gilt {{< duration fresh-authentication-window >}} lang als Nachweis.

{{< screenshot src="preferences-admin" alt="Die Seite Network Access unter Administration in Preferences. Ein Hinweis am oberen Rand besagt, dass die Sitzung bis zu einer angegebenen Uhrzeit bestätigt ist, und enthält die Schaltfläche End Now." caption="Klicken Sie auf End Now, wenn Sie einen gemeinsam genutzten Computer verlassen." >}}

### Was eine erhöhte Berechtigung erfordert {#what-needs-elevation}

- Ein Passwort ändern oder festlegen, die E-Mail-Adresse ändern und die Verknüpfung mit einem Anmeldeanbieter aufheben
- Einen Passkey hinzufügen, umbenennen und entfernen
- Einer App erlauben, Ihr Konto zu verwenden
- Einen Worker registrieren: seinen Code genehmigen, einen Registrierungsschlüssel erstellen, einen SSH-Rechner zum ersten Mal verbinden oder **Run local Worker on this device** einschalten
- Eine App registrieren, sie bearbeiten, für sie bürgen und ändern, ob sie eine erhöhte Berechtigung anfordern kann
- Die Verwaltung des Hubs, auch der reine Lesezugriff darauf

Einige Aktionen entziehen nur Zugriff. Sie erfordern keine erhöhte Berechtigung, weil sie schnell möglich sein müssen: **Revoke**, **Disconnect** und **Retire** für eine App, **Sign Out** für eine Sitzung, **Deny** für den Code eines neuen Workers und **Deregister…** für einen Worker.

### So weisen Sie Ihre Identität nach {#how-you-prove-your-identity}

| Ihr Konto hat | Nachweis Ihrer Identität |
| --- | --- |
| Ein Passwort | Das Passwort |
| Einen Passkey | Der Passkey |
| Nur einen verknüpften Anmeldeanbieter | Eine neue Anmeldung bei diesem Anbieter |
| Nichts davon | Nicht möglich. Innerhalb von {{< duration fresh-authentication-window >}} nach einer Anmeldung können Sie ein erstes Passwort oder einen ersten Passkey hinzufügen, wenn Ihre E-Mail-Adresse bestätigt ist. |

Im Distributed-Modus öffnet LeapMux Desktop dafür Ihren Webbrowser.

Ein Anmeldeanbieter ist ein schwacher Nachweis. Er zeigt nur, dass Ihr Browser dort noch angemeldet ist. GitHub zum Beispiel lässt sich nicht anweisen, das Passwort erneut abzufragen. Fügen Sie ein Passwort oder einen Passkey hinzu, um eine echte zweite Prüfung zu erhalten.

### Erhöhte Berechtigung auf der Befehlszeile {#elevation-on-the-command-line}

Ein Befehl fragt nie im Terminal nach Ihrem Passwort. Wenn er eine erhöhte Berechtigung benötigt, öffnet er Ihren Browser, oder er gibt eine Adresse und einen kurzen Code aus, den Sie in einem beliebigen Browser eingeben. Sobald Sie dort bestätigt haben, läuft der Befehl weiter.

- **Zugangsdaten können sich nicht selbst bestätigen.** Nur ein angemeldeter Browser kann die Identität bestätigen. Wer die Datei mit den Zugangsdaten stiehlt, kann daher keine neue erhöhte Berechtigung erlangen, aber eine noch gültige verwenden.
- **Bei einem Skript gibt es niemanden, der bestätigt.** Ein Befehl, der eine erhöhte Berechtigung benötigt, schlägt sofort fehl, wenn er ohne Terminal läuft. Planen Sie Jobs so, dass sie keine erhöhte Berechtigung benötigen.
- **Ein Tab in LeapMux erhält nie eine erhöhte Berechtigung.** Für die Zugangsdaten eines Agents oder eines Terminals ist sie nicht möglich.

Sechs Administratorbefehle akzeptieren nur eine Browsersitzung oder eine Anmeldung mit `leapmux auth login`, weil sie Konten erstellen oder übernehmen:

- `admin user create`, `reset-password`, `grant-admin` und `revoke-admin`
- `admin user update` mit `--email` oder `--email-verified`
- `admin api-token issue`, weil ein Token für ein Konto im Namen des Kontoinhabers handelt

Diensttoken und andere Apps lehnt der Hub dort ab, auch mit erhöhter Berechtigung.

## Was in Ihrem Namen handeln kann und wie lange {#what-can-act-as-you-and-for-how-long}

| Zugangsdaten | Wer sie hat | Zugriffsumfang | Wie lange sie gelten |
| --- | --- | --- | --- |
| Sitzung | Ihr Browser oder LeapMux Desktop. Unter [**Sessions**](/docs/preferences/account/#sign-out-another-device) wird jede Sitzung angezeigt. | Alles in Ihrem Konto | 7 Tage ohne Nutzung |
| Zugangsdaten einer App | Der Befehl `leapmux` nach einer Anmeldung oder eine [verbundene App](/docs/preferences/account/#connected-apps) | Die [Berechtigungen](/docs/self-hosting/app-authorization/), die Sie erlaubt haben | {{< duration refresh-token digits >}} ohne Nutzung und höchstens {{< duration absolute-cap digits >}} |
| Diensttoken | Ein Skript. Ein Administrator [stellt das Token aus](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script). | Die Berechtigungen, die der Administrator ausgewählt hat | Die Zeit in `--ttl`, höchstens {{< duration absolute-cap digits >}}. Ein neues Passwort für das Konto beendet die Gültigkeit früher. |
| Delegierungstoken | Ein Worker, für den Befehl `leapmux` in seinen Agent- und Terminal-Tabs | [Alle Worker und Workspaces des Besitzers](/docs/security/trust-model/#what-an-agent-can-reach), aber nicht die Verwaltung | {{< duration access-token digits >}}. Der Worker erneuert das Token, solange einer dieser Tabs geöffnet ist. |
| Zugangsdaten eines Workers | Ein Worker, in `credentials.json` | Die Verbindung dieses Workers und neue Delegierungstoken für seinen Besitzer | Bis Sie den Worker abmelden |

Die Zugangsdaten einer App bestehen aus zwei Secrets. Das Zugriffstoken gilt {{< duration access-token >}} lang. Mit dem Refresh-Token erhält die App ein neues Zugriffstoken. Wenn jemand ein altes Refresh-Token mehr als 60 Sekunden nach dessen Ersetzung verwendet, geht der Hub von einem Diebstahl aus und macht die Zugangsdaten ungültig.

Einige Secrets gelten nur kurze Zeit:

- **Der Autorisierungscode** einer App gilt {{< duration authorization-code-ttl >}} lang.
- **Ein Gerätecode** gilt {{< duration device-code-ttl >}} lang.
- **Der Code eines neuen Workers** gilt {{< duration registration-code-ttl >}} lang. Er gewährt keinen Zugriff, bevor Sie ihn genehmigen.
- **Der Registrierungsschlüssel** eines Workers gilt {{< duration registration-key-ttl >}} lang.

### Was eine App nie tun kann {#what-an-app-can-never-do}

Eine App erhält einen Teil Ihrer eigenen Rechte, aber nie ein Recht, das Sie selbst nicht haben. Keine Berechtigung für Ihr Konto ermöglicht einer App diese Aktionen:

- Einen Passkey hinzufügen oder entfernen
- Ihre E-Mail-Adresse ändern
- Die Verknüpfung mit einem Anmeldeanbieter aufheben
- Den Zugriff einer anderen App beenden
- Ihre Sitzungen anzeigen oder eine davon beenden. Der Befehl `leapmux` ist die Ausnahme: Nach `leapmux auth login` kann er beides.

Eine App mit einer `admin:`-Berechtigung handelt für einen Administrator und kann daher auf dem Hub mehr tun. Zum Beispiel kann eine solche App andere Apps außer Betrieb nehmen, Konten löschen oder einen Anmeldeanbieter entfernen.

Ihr Passwort steht nicht auf dieser Liste. Eine App mit der Berechtigung `account:write` kann es ändern, wenn ihre Registrierung eine erhöhte Berechtigung zulässt und Sie im Browser bestätigen. Wenn Sie den Zugriff der App beenden, bleibt das neue Passwort bestehen. Erlauben Sie `account:write` zusammen mit einer erhöhten Berechtigung nur einer App, der Sie Ihr gesamtes Konto anvertrauen.

Bei den Berechtigungen `memory:write` und `automation:write` ist dieselbe Vorsicht geboten. Eine App mit `memory:write` kann die [Anweisungen](/docs/workspace/shared-memory/) schreiben, die Ihre Agents auf jedem Rechner befolgen, und eine App mit `automation:write` kann [Automatisierungen](/docs/automations/) planen, die Befehle ausführen und Agents starten, selbst nachdem sich die App getrennt hat.

Die Webhook-Eingangsendpunkte von Automatisierungen akzeptieren nur OAuth-Bearer-Token mit `automation:fire` (für Doorbell-Endpunkte) oder `automation:deposit` (für Sealed-Mailbox-Endpunkte) und lehnen Sitzungs-Cookies von Browsern immer ab. Das Verwalten von Web-Push-Abonnements und Messaging-Kanälen auf einem Worker erfordert eine direkte Sitzung des Besitzers mit `worker:admin`; Agents in Tabs können keine Benachrichtigungskanäle erstellen, ändern oder löschen.

Wenn der Hub E-Mails senden kann und Ihre Adresse bestätigt ist, schreibt er Ihnen jedes Mal, wenn eine App Zugangsdaten für Ihr Konto erhält, und jedes Mal, wenn ein Worker registriert wird. Ein Worker behält seinen Zugriff, auch wenn Sie Ihr Passwort ändern. [Melden Sie daher jeden Worker ab](/docs/machines/workers/#remove-a-machine), den Sie nicht kennen.

## Schutz vor Rateversuchen {#protection-against-guessing}

- **Ratenlimits:** Der Hub begrenzt falsche Passwörter, von reCAPTCHA v3 oder Turnstile abgelehnte Captchas, fehlgeschlagene Identitätsnachweise, Änderungen der E-Mail-Adresse, falsche Codes neuer Worker und Anfragen ohne Anmeldung. Einige Limits gelten pro IP-Adresse. Bei IPv6 zählt ein Limit jedes /64-Netzwerk als eine Adresse. Legen Sie hinter einem Reverse-Proxy `trusted_proxy_ranges` fest. Andernfalls sieht der Hub für alle Benutzer dieselbe Adresse, und die falschen Passwörter einer einzigen Person können alle aussperren.
- **Benutzernamen und E-Mail-Adressen:** Eine abgelehnte Anmeldung dauert bei einem Benutzernamen, den es nicht gibt, genauso lange wie bei einem vorhandenen. Wenn der Hub E-Mails senden kann, führt eine Registrierung mit einer Adresse, die bereits zu einem Konto gehört, zur selben Antwort wie eine mit einer neuen Adresse, und der Hub schreibt dem Inhaber der Adresse eine E-Mail. Ob ein Benutzername vergeben ist, zeigt die Registrierung weiterhin an.
- **Passkeys:** Eine Anmeldung mit einem Passkey fragt nicht nach einem Benutzernamen. Eine fremde Person kann damit also nicht herausfinden, welche Konten einen Passkey haben. Der Hub lehnt einen unbekannten Passkey, einen entfernten Passkey und den Passkey eines gelöschten Kontos mit derselben Meldung ab. Der Grund steht im Log des Hubs.
- **Captcha:** Ein Captcha schützt die Anmeldung, die Registrierung und die Kontowiederherstellung. Das eingebaute Captcha benötigt HTTPS. Setzen Sie `public_url` daher auf die HTTPS-Adresse. Andernfalls akzeptiert der Hub eine Anmeldung ohne Captcha und schreibt eine Warnung in sein Log.

Die Werte und die genauen Regeln finden Sie in der [Konfigurationsreferenz](/docs/self-hosting/configuration-reference/#rate-limits).

## Checkliste für Administratoren {#checklist-for-administrators}

1. Stellen Sie den Hub über HTTPS bereit und legen Sie `public_url`, `secure_cookies` und `trusted_proxy_ranges` fest. Siehe [Reverse-Proxy](/docs/self-hosting/reverse-proxy/).
2. Erstellen Sie den Administrator, bevor andere Personen den Hub erreichen können.
3. Sichern Sie die Datenbank und `encryption.key` zusammen und bewahren Sie die Kopie verschlüsselt auf. Siehe [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/).
4. Speichern Sie keine Anmeldung mit `admin:`-Berechtigungen unter einem Betriebssystemkonto, unter dem auch Agents laufen.
5. Behandeln Sie einen Registrierungsschlüssel und die Datei `credentials.json` eines Workers wie Passwörter.
6. Führen Sie jeden Worker unter einem Konto aus, das nicht `root` ist und das `sudo` nicht ohne Passwort verwenden kann. Siehe [Was ein Agent erreichen kann](/docs/security/trust-model/#what-an-agent-can-reach).
7. Zeigen Sie Ihren Benutzern, wie sie [einen geänderten Worker-Schlüssel prüfen](/docs/machines/workers/).
8. Wenn eine Person ausscheidet, führen Sie `leapmux admin user delete <user>` aus. Dieser Befehl macht alle Zugangsdaten des Benutzers ungültig, meldet jeden Worker ab und löscht die Workspaces.

## Verwandte Seiten {#related}

- Die Seite [Zugriff beenden](/docs/security/end-access/) zeigt, wie Sie jede Art von Zugriff beenden und was nach einem Diebstahl zu tun ist.
- Die Seite [Konto und verbundene Apps](/docs/preferences/account/) zeigt jeden Schritt in der App: Passkeys, Wiederherstellung und App-Berechtigungen.
- Die Seite [Vertrauensmodell](/docs/security/trust-model/) beschreibt, was der Hub sehen kann und was die Verschlüsselung nicht schützt.
- Die Seite [Einen laufenden Hub verwalten](/docs/self-hosting/admin-cli/) enthält die Befehle für Konten und Token.
