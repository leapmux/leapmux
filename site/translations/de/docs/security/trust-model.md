---
title: "Vertrauensmodell"
description: "Was ein LeapMux-Hub sehen kann, warum die Verschlüsselung nicht vor einem kompromittierten Hub schützt und was Agents, Tabs und SSH-Rechner erreichen können."
type: docs
weight: 1
source_blob: 5a22748c9a5169cf9f0c3c0b39730ad1fd3c4ab9
---

Diese Seite beschreibt, was der Hub sehen kann, wovor die Verschlüsselung Sie nicht schützt und was ein Agent erreichen kann. Der Hub ist der Server zwischen Ihrer App und Ihren Rechnern. Auf der Startseite von LeapMux heißt er Relay-Server.

Das Wichtigste in Kürze:

- **Ein Hub, der Nachrichten nur weiterleitet, kann Ihre Arbeit nicht lesen.** Die App und der Worker, also das Programm, das Ihre Agents ausführt, übertragen Chats, Terminals und Dateien Ende-zu-Ende-verschlüsselt.
- **Die Verschlüsselung schützt Sie nicht vor einem kompromittierten Hub.** Der Hub entscheidet, wer Sie sind. Ein Hub, den ein Angreifer kontrolliert, kann auf Ihren Rechnern in Ihrem Namen handeln.
- **Ein Agent kann alles tun, was das Konto seines Workers tun kann.** Ein Worktree trennt Dateien. Er ist keine Sandbox.

Verwenden Sie daher einen Hub, den Sie selbst betreiben, oder einen, dessen Betreiber Sie Ihre Rechner anvertrauen.

```mermaid
flowchart LR
    Frontend["Frontend (Browser oder LeapMux Desktop)"]
    Hub["Hub (Konten, Layouts, Weiterleitung)"]
    Worker["Worker (Agents, Terminals, Dateien)"]

    Frontend <-->|"HTTPS"| Hub
    Hub <-->|"HTTPS und WebSocket"| Worker
    Frontend -.->|"Ende-zu-Ende-verschlüsselter Kanal, vom Hub weitergeleitet"| Worker
```

Die gepunktete Linie ist der verschlüsselte Kanal. Er läuft durch den Hub, aber der Hub kann ihn nicht lesen. Den übrigen Datenverkehr auf den durchgezogenen Linien kann der Hub lesen, zum Beispiel Ihre Anmeldung und das Layout Ihrer Workspaces.

## Was der Hub sehen kann und was nicht {#what-the-hub-can-and-cannot-see}

In dieser Tabelle steht „der Hub“ für alle, die seinen Arbeitsspeicher, seine Logs oder seine Datenbank zusammen mit der Schlüsseldatei lesen können.

| Das **kann** der Hub sehen | Das kann der Hub **nicht** sehen |
| --- | --- |
| Ihren Benutzernamen, Ihren Anzeigenamen, Ihre E-Mail-Adresse und den Hash Ihres Passworts | Ihre Chats mit Agents: Prompts, Antworten, Tool-Aufrufe und deren Ergebnisse |
| Ihre Anmeldungen: den Zeitpunkt, die IP-Adresse und den Browser oder die App | Was Sie in ein Terminal eingeben, und dessen Ausgabe |
| Ihre Passkeys (öffentlicher Teil), verknüpfte Anmeldeanbieter, verbundene Apps und deren Berechtigungen | Den Inhalt von Dateien und Diffs |
| Welche von drei Größen der verschlüsselte Titel jedes Workspaces hat | Die Titel von Workspaces und Tabs sowie die Namen, Pfade und Branches Ihrer Repositorys |
| Ihr Layout: den Typ, die Position und den Worker jedes Tabs sowie die Größe von Kacheln und Fenstern | Die Seiten in Ihren Browser-Tabs |
| Welche Ansicht ein Datei-Tab oder ein Artefakt-Tab zeigt, zum Beispiel einen Diff | Ihre Artefakte und deren Titel |
| Ihre Worker: ID, öffentliche Schlüssel, IP-Adresse, Online-Status und Zeitpunkt der letzten Verbindung | Den Namen, den Hostnamen und das Betriebssystem eines Workers |
| Dass ein Workspace einen angehefteten Ordner hat und auf welchem Worker | Den Pfad dieses Ordners |
| Ihre Kontoeinstellungen und welcher Ihrer Clients aktiv ist | Ihren Tokenverbrauch und Ihre Kosten |
| Den Zeitpunkt und die Größe jeder verschlüsselten Nachricht | Den Inhalt verschlüsselter Nachrichten |

### Wie LeapMux die Titel von Workspaces schützt {#how-leapmux-protects-workspace-titles}

Der Hub speichert die Titel Ihrer Workspaces, weil jedes Ihrer Geräte sie benötigt. Ihre Geräte verschlüsseln jeden Titel, bevor sie ihn senden. Den Titelschlüssel bewahren Ihre Geräte und Ihre Worker auf, und der Hub erhält nur den verschlüsselten Titel. Ein verschlüsselter Titel ist immer 256, 512 oder 1.024 Byte groß. Der Hub erfährt daher nur, welche dieser drei Größen ein Titel benötigt.

Der Schlüssel schützt die Titel vor einem Hub, der seinen Arbeitsspeicher, seine Datenbank und seinen Datenverkehr liest. Dieser Schutz hat zwei Grenzen:

- **Ein Hub, der gegen Sie arbeitet, kann an die Titel gelangen.** Er kann Ihrer App einen falschen Schlüssel geben, der angeblich zu einem Worker gehört, den die App noch nie gesehen hat. Die App sendet den Titelschlüssel dann an den Hub statt an den Worker. Der Hub kann auch einem Worker einen Titelschlüssel geben, den der Hub selbst erstellt hat. Ein neues Gerät, das diesen Schlüssel vom Worker erhält, verschlüsselt Titel dann in einer Form, die der Hub lesen kann.
- **Ein Worker, den Sie entfernt haben, behält den alten Titelschlüssel.** Wenn Sie einen weiteren Worker haben, erstellt eines Ihrer Geräte nach dem Entfernen einen [neuen Titelschlüssel](/docs/self-hosting/managing-workers/#remove-a-worker), sodass der entfernte Worker die Titel, die Sie von da an schreiben, nicht lesen kann. Ohne einen weiteren Worker bleibt der alte Titelschlüssel in Verwendung, bis Sie einen Worker hinzufügen. Ältere Titel, die der entfernte Worker gespeichert hat, kann er weiterhin lesen.

Der Abschnitt [Ihren Recovery Key speichern](/docs/preferences/account/#save-your-recovery-key) zeigt, wie Sie eine Kopie des Titelschlüssels aufbewahren.

## Wovor die Verschlüsselung Sie nicht schützt {#what-the-encryption-does-not-protect-you-from}

Der Worker kann nicht prüfen, wer einen Kanal öffnet. Der Hub meldet Sie an und teilt dem Worker mit, wer Sie sind. Die Verschlüsselung bietet daher keinen Schutz vor Folgendem:

- **Ein kompromittierter oder bösartiger Hub.** Er kann in Ihrem Namen einen eigenen Kanal zu Ihrem Worker öffnen und dann Dateien lesen und Befehle ausführen. Er kann auch veränderten Code an Ihren Webbrowser senden.
- **Ein Administrator des Hubs.** Ein Administrator kann Ihr Passwort zurücksetzen und sich in Ihrem Namen anmelden oder ein Token für Ihr Konto ausstellen.
- **Ihr Anmeldeanbieter.** Wer Ihr Konto bei GitHub, Google oder einem anderen verknüpften Anbieter kontrolliert, kann sich in Ihrem Namen anmelden.
- **Gestohlene Sitzungen oder Zugangsdaten.** Wer das Sitzungs-Cookie Ihres Browsers oder die Datei mit den Zugangsdaten des Befehls `leapmux` kopiert, kann in Ihrem Namen handeln, bis Sie [diesen Zugriff beenden](/docs/security/end-access/).
- **Personen mit Zugang zum Rechner des Workers.** Der Worker speichert Ihre Unterhaltungen und Terminalausgaben in einer [Datei ohne Verschlüsselung](/docs/security/encryption-and-data/#on-a-worker).

LeapMux Desktop und der Befehl `leapmux` beseitigen eines dieser Risiken. Beide führen den Code aus, den Sie installiert haben. Ein Hub kann ihnen daher keinen veränderten Code senden. Die anderen Risiken bleiben bestehen.

### Was der Schlüssel eines Workers beweist {#what-the-key-of-a-worker-proves}

Jeder Worker hat einen eigenen Schlüssel. Ihre App merkt sich den Schlüssel bei der ersten Verbindung. Wenn der Schlüssel später abweicht, stellt LeapMux keine Verbindung her und bittet Sie, ihn zu prüfen. Die Seite [Ihre Rechner (Worker)](/docs/machines/workers/) zeigt die Schritte.

Der Schlüssel hat Grenzen:

- **Bei der ersten Verbindung** hat LeapMux keinen früheren Schlüssel zum Vergleichen. LeapMux akzeptiert den Schlüssel, den der Hub bekannt gibt. Ein kompromittierter Hub kann daher einen falschen Schlüssel liefern. Vergleichen Sie zur Prüfung den SHA-256-Wert unter **Preferences → Advanced → Trusted Worker keys** mit der Zeile `Key SHA-256` von `leapmux daemon worker status` auf dem Rechner. Die Seite [Ihre Rechner (Worker)](/docs/machines/workers/#when-the-key-of-a-machine-changed) enthält den Befehl für jede Art von Rechner.
- **In einem Webbrowser** kommt der Code, der die Schlüssel vergleicht, vom Hub.
- **Ein kompromittierter Hub** kann weiterhin auf dem echten Worker in Ihrem Namen handeln, auch ohne einen anderen Schlüssel.

## Was ein Agent erreichen kann {#what-an-agent-can-reach}

Ein Agent ist ein Programm auf dem Rechner des Workers. Er läuft unter dem Betriebssystemkonto des Workers:

- Er kann jede Datei dieses Kontos lesen und ändern, auch außerhalb der Ordner, die Sie ausgewählt haben. Die [Berechtigungen](/docs/agents/permissions/) bestimmen, wann er Sie vorher fragt.
- Er kann die Zugangsdaten dieses Kontos lesen: SSH-Schlüssel, Git-Token, die Schlüsseldatei des Workers, den Titelschlüssel Ihrer Workspaces und die gespeicherte Anmeldung des Befehls `leapmux`.
- Er kann zu `root` werden, wenn dieses Konto `sudo` ohne Passwort verwenden kann oder zur Gruppe `docker` gehört.
- Im [Solo-Modus](#solo-mode) kann er sich außerdem ohne Anmeldung mit dem lokalen Socket von LeapMux verbinden und ist dann ein Administrator.

Nur das Betriebssystem kann das verhindern. Führen Sie den Worker unter einem eigenen Konto, in einem Container oder in einer virtuellen Maschine aus.

Das erste Konto eines Cloud-Servers kann `sudo` oft ohne Passwort verwenden. Um ein Konto zu prüfen, führen Sie diese Befehle in seiner Shell aus:

```bash
sudo -k
sudo -n true
```

Der erste Befehl sorgt dafür, dass `sudo` ein zuvor eingegebenes Passwort vergisst. Wenn der zweite Befehl einen Fehler ausgibt, kann dieses Konto `sudo` nicht ohne Passwort verwenden. Wenn er nichts ausgibt, ist es möglich. Verwenden Sie dann ein anderes Konto für den Worker.

In einem Agent- oder Terminal-Tab benötigt der Befehl `leapmux` keine Anmeldung. Der Worker besitzt ein einziges Delegierungstoken für alle seine Tabs und verwendet es für diese Befehle. Dieses Token handelt für den Besitzer des Workers:

- **Es erreicht** alle Workspaces des Besitzers sowie die Agents, Terminals, Dateien und Browser-Tabs auf **jedem** Worker des Besitzers.
- **Es kann Folgendes nicht:** den Hub verwalten, das Passwort oder das Profil des Kontos ändern, einen Worker registrieren oder abmelden, Entwicklertools einrichten oder einen Workspace erstellen, umbenennen, archivieren oder löschen. Auch den Schlüssel für die Titel Ihrer Workspaces kann es nicht lesen.
- **Es erlaubt keinem Agent, über seine eigenen Berechtigungen zu entscheiden.** Ein Agent kann seine eigenen Anfragen nicht beantworten, seine Berechtigungen nicht ändern und sich selbst keinen Slash-Befehl senden, den sein Anbieter ausführt. Auch Terminals und Agents, die er geöffnet hat, können dies auf keinem Worker für ihn tun. Ein Agent kann jedoch für jeden Agent entscheiden, außer für die Agents, die ihn direkt oder über einen anderen Agent geöffnet haben: Er kann die Anfragen eines Agents beantworten, den er geöffnet hat, und dessen Berechtigungen ändern. Dasselbe kann er bei einem Agent tun, den Sie selbst geöffnet haben.
- **Es erlaubt einem Agent, einen anderen Agent mit weiter reichenden Berechtigungen als seinen eigenen zu öffnen,** zum Beispiel mit **Bypass permissions**. Die Genehmigungsanfrage für den Befehl `leapmux` ist Ihre einzige Gelegenheit, dies abzulehnen. Wählen Sie deshalb keine Berechtigung aus, mit der jeder `leapmux`-Befehl ohne Rückfrage läuft.
- **Es wird ungültig,** wenn der letzte Agent oder das letzte Terminal auf dem Worker geschlossen wird, oder {{< duration access-token >}}, nachdem der Worker es zuletzt erneuert hat. Nachdem Sie diesen Worker abgemeldet haben, erreicht das Token keinen anderen Worker, und niemand kann es erneuern.

Diese Grenzen schützen vor Versehen. Ein bösartiges Programm halten sie nicht auf, denn es kann eine Anmeldung verwenden, die Sie auf dem Rechner gespeichert haben, oder Text in ein Terminal eingeben, das Sie geöffnet haben. Führen Sie `leapmux auth login` mit `admin:`-Berechtigungen daher nicht unter einem Betriebssystemkonto aus, unter dem auch Agents laufen.

Um die Agents Ihrer anderen Worker von einem Rechner fernzuhalten, [deaktivieren Sie deren Zugriff](/docs/self-hosting/managing-workers/#refuse-your-other-workers) auf dem betreffenden Rechner.

Wenn zwei Projekte einander nicht erreichen dürfen, geben Sie jedem ein eigenes LeapMux-Konto und einen eigenen Worker unter einem eigenen Betriebssystemkonto.

## Solo-Modus {#solo-mode}

Im Solo-Modus laufen der Hub und ein Worker auf Ihrem Computer, und ein einziges Konto mit dem Namen `solo` besitzt alles.

- **Programme Ihres Betriebssystemkontos benötigen keine Anmeldung.** Diese Programme verbinden sich über einen lokalen Socket, und LeapMux prüft, ob die Gegenseite unter demselben Konto läuft. Jedes dieser Programme ist ein vollwertiger Administrator von LeapMux.
- **Niemand kann LeapMux Desktop über das Netzwerk erreichen,** bis Sie unter **Preferences → Administration → Network Access** eine Adresse hinzufügen. `leapmux up` lauscht auf `127.0.0.1:4327`. Diese Adresse können nur Programme auf demselben Computer erreichen.
- **Ein Webbrowser benötigt immer das Passwort.** Das gilt auch auf demselben Computer.

{{< callout type="warning" >}}
Solange das Konto `solo` kein Passwort hat, können alle, die den Port erreichen, das Passwort festlegen und Ihre LeapMux-Instanz übernehmen. Legen Sie das Passwort fest, bevor Sie eine Adresse hinzufügen, die andere Computer erreichen können.

Eine Webseite, die Sie öffnen, kann dies nicht ausnutzen: Solange das Konto kein Passwort hat, antwortet LeapMux nur unter `localhost`, unter einer IP-Adresse und unter den Adressen, die Sie konfiguriert haben.
{{< /callout >}}

Wenn eine andere Person das Passwort zuerst festgelegt hat, ersetzen Sie es auf dem Computer, auf dem LeapMux läuft. Dadurch wird jeder Browser abgemeldet. Öffnen Sie in LeapMux Desktop **Preferences → Account** und klicken Sie auf **Change Password**. Bei `leapmux up` verwenden Sie [`leapmux recover reset-password solo`](/docs/self-hosting/recover/#reset-a-password).

In den Modi `hub` und `dev` gewährt der lokale Socket keinen solchen Zugriff. Dort müssen sich alle anmelden.

## Rechner über SSH {#machines-over-ssh}

Wenn Sie [einen Rechner über SSH hinzufügen](/docs/machines/ssh-hosts/), führt ein Worker, der Ihnen gehört, das Programm `ssh` aus und startet LeapMux auf dem anderen Rechner. Dieser Worker ist das Gateway. Der Hub führt `ssh` nie aus und erhält nie Ihre Liste der SSH-Rechner, Ihre Schlüssel oder Ihre SSH-Konfiguration.

LeapMux prüft zwei Identitäten, und keine ersetzt die andere:

- **Der SSH-Host-Schlüssel** beweist, dass das Gateway mit dem richtigen Rechner kommuniziert. OpenSSH prüft ihn anhand von `known_hosts`. LeapMux zeigt Ihnen einen neuen Schlüssel zuerst an und lehnt einen geänderten Schlüssel ab. Die SSH-Konfiguration des Gateway-Kontos kann diese Prüfung ausschalten. Siehe [Host-Schlüssel](/docs/machines/ssh-options/#host-keys).
- **Der Schlüssel des Workers** beweist, dass Ihre App über den Hub mit dem richtigen Worker kommuniziert.

Ein Gateway bringt ein zusätzliches Risiko mit sich. Ein kompromittierter Hub kann in Ihrem Namen handeln. Er kann Ihr Gateway daher auch auffordern, mit den SSH-Schlüsseln seines Kontos Verbindungen zu anderen Rechnern aufzubauen. LeapMux selbst akzeptiert keine SSH-Option, die einen Befehl ausführt, und leitet Ihren SSH-Agent nicht weiter, es sei denn, Sie schalten das ein. OpenSSH liest jedoch weiterhin die Datei `~/.ssh/config` des Kontos, und diese Datei kann Befehle ausführen, zum Beispiel mit `ProxyCommand`.

Schalten Sie das Gateway auf einem Worker, der sich mit keinem anderen Rechner verbindet, mit `--ssh-enabled=false` aus. Siehe [SSH-Verbindungen steuern](/docs/self-hosting/managing-workers/#control-ssh-connections).

## Inhalte, die nicht von Ihnen stammen {#content-that-you-did-not-write}

- **Git-Repositorys.** Git kann Programme ausführen, die in der Datei `.git/config` eines Repositorys festgelegt sind. Wenn LeapMux ein Repository liest, schaltet es den Dateisystemmonitor und die externen Diff-Programme aus. Filter schaltet es nicht aus, und Agents und Terminals führen Git ohne diesen Schutz aus. Öffnen Sie daher keinen Repository-Ordner, den Sie als Archivdatei von jemandem erhalten haben, dem Sie nicht vertrauen. Ein normales `git clone` kopiert diese Datei nicht.
- **HTML-Artefakte.** LeapMux zeigt ein HTML-Artefakt ohne dessen Skripte an. Wenn Sie auf **Run Preview** klicken, läuft das Skript isoliert, ohne Zugriff auf das Netzwerk, Ihre Dateien oder LeapMux. Die Seite [Artefakte](/docs/workspace/artifacts/) beschreibt die Vorschau.
- **Webseiten.** Ein Browser-Tab läuft auf dem Rechner des Workers und erreicht das Netzwerk dieses Rechners. Wenn Sie sich dort anmelden, kann ein Agent lesen, was Sie senden, auch [das Passwort](/docs/workspace/browser/#sign-in-for-an-agent).

## Verwandte Seiten {#related}

- Die Seite [Anmeldung und erhöhte Berechtigung](/docs/security/authentication/) enthält die Gültigkeitsdauer aller Zugangsdaten und die Checkliste für Administratoren.
- Die Seite [Verschlüsselung und Daten](/docs/security/encryption-and-data/) führt auf, wo jedes Secret gespeichert ist.
- Die Seite [Kryptografie](/docs/security/cryptography/) spezifiziert den Handshake und seine Grenzwerte.
