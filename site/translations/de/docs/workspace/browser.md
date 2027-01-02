---
title: "Browser-Tabs"
description: "Echte Webseiten neben Ihren Agents: Bedienen Sie sie selbst oder sehen Sie einem Agent zu, fragen Sie etwas zu einem Element und melden Sie sich bei Bedarf an."
type: docs
weight: 10
source_blob: 3309393a318b16b62bbccb1747304fd614d5d952
---

Ein **Browser-Tab** zeigt eine echte Webseite neben Ihren Agents. Sie und Ihre Agents verwenden die Seite gemeinsam: Entweder steuern Sie die Seite, und die Agents sehen zu, oder umgekehrt. Der Browser läuft auf dem Rechner Ihres Agents. `localhost` ist daher dieser Rechner. Den Entwicklungsserver eines Agents können Sie ohne Tunnel öffnen, auch auf einem Remote-Rechner.

Diese Seite beschreibt, was Sie selbst am Bildschirm tun. Agents verwenden Befehle, die die Seite [Den Browser einem Agent überlassen](/docs/cli/agent-browser/) erklärt. Wie Sie den Browser eines Rechners auswählen oder einschränken, beschreibt die Seite [Browser auf einem Worker](/docs/self-hosting/worker-browser/).

## Eine Seite öffnen {#open-a-page}

1. Wählen Sie den Tab des Agents aus, dessen Seite Sie sehen möchten. Der neue Browser-Tab verwendet denselben Rechner und denselben Ordner.
2. Klicken Sie in der [Tab-Leiste](/docs/workspace/open-a-tab/) auf **New Browser** (ein Globus) oder drücken Sie `⇧⌘B` / `Ctrl+Shift+B`.
3. Geben Sie unter **URL** eine Adresse ein, zum Beispiel `localhost:5173`.
4. Klicken Sie auf **Open**.

Die Seite erscheint im Tab. In einer Zeile darüber steht **You control this browser. Agents wait.** (Sie steuern diesen Browser. Agents warten.)

Das Öffnen des ersten Browser-Tabs auf einem Rechner dauert länger, weil LeapMux einen Browser von etwa 200 MB herunterlädt. LeapMux verwendet nie Ihren eigenen Chrome-Browser. Ein Browser-Tab hat daher weder Ihre Erweiterungen noch Ihre Anmeldungen.

Wenn Sie den Port nicht kennen, lassen Sie **URL** leer. Die leere Seite listet die Entwicklungsserver auf, die auf dem Rechner laufen, und zu jedem den Agent oder das Terminal, das ihn ausführt. Klicken Sie auf einen Server, um ihn zu öffnen.

Die Adresse kann ein Port, ein Host oder eine vollständige URL sein. Ohne `http://` oder `https://` verwendet LeapMux `http://` für einen Port, `localhost`, eine private IP-Adresse und einen Namen ohne Punkt wie `devbox`. Für jeden anderen Host verwendet es `https://`. Ein Browser-Tab öffnet nur Adressen mit `http://` und `https://` und die leere Seite `about:blank`. Er kann daher keine Datei mit `file://` öffnen.

## Die Seite verwenden {#use-the-page}

Während Sie den Tab steuern, nimmt die Seite Ihre Klicks und Tastatureingaben entgegen, und Kopieren und Einfügen verwenden Ihre eigene Zwischenablage.

- **Mehrere Seiten:** Ein Browser-Tab enthält bis zu 16 Seiten. Ein Link, der ein neues Fenster öffnet, fügt eine Seite hinzu. Wechseln Sie zwischen den Seiten im Menü **Pages**, das die aktuelle Seite zeigt, zum Beispiel `p1`.
- **Vor und zurück:** Solange ein Browser-Tab den Fokus hat, durchlaufen **Go Back** und **Go Forward** zuerst den eigenen Verlauf der Seite und gehen danach in Ihrem [LeapMux-Navigationsverlauf](/docs/workspace/tabs/#navigate-back-and-forward) weiter.
- **Ein Smartphone-Layout testen:** Öffnen Sie **Viewport Size** und wählen Sie **390 × 844**. Mit **Fit to Pane** folgt die Seite wieder der Größe der Kachel.
- **Zwei Konten gleichzeitig:** Jeder temporäre Browser-Tab hat eigene Cookies. Melden Sie sich in jedem Tab mit einem anderen Konto an oder verwenden Sie ein persistentes Profil (siehe unten).
- **Dateien:** Wenn die Seite eine Datei anfordert, wählen Sie eine mit **From this device** oder **From Artifacts** aus. Sie können höchstens 8 Dateien auf einmal übergeben, mit insgesamt höchstens 15 MiB.
- **Auf einem Smartphone:** Tippen Sie auf ein Textfeld, um etwas einzugeben. Wenn sich die Tastatur nicht öffnet, tippen Sie auf **Show Keyboard**. Die Seite lässt sich nicht mit zwei Fingern zoomen. **Select Element**, **Activity** und **Record** befinden sich im Menü **More** (`⋯`).

## Die Kontrolle übernehmen und zurückgeben {#take-control-and-hand-it-back}

Die Zeile über der Seite zeigt, wer den Tab steuert.

| Text der Zeile | Was Sie tun können |
| --- | --- |
| **Agents control this browser** | Zusehen. Die Seite ignoriert Ihre Klicks und Tastatureingaben. |
| **You control this browser. Agents wait.** | Die Seite verwenden. Ein Agent kann nicht klicken, nichts eingeben und keine Adresse öffnen. |

{{< screenshot src="browser-tab-agent-control" alt="Ein Browser-Tab mit der Einstellungsseite einer Abrechnungs-App. Die Symbolleiste ist deaktiviert, und in der Zeile über der Seite steht „Agents control this browser“ neben der Schaltfläche zum Übernehmen der Kontrolle." caption="Ein Agent steuert diesen Tab. Sie sehen zu, bis Sie die Kontrolle übernehmen." >}}

Ein Tab, den ein Agent öffnet, steht zu Beginn unter der Kontrolle der Agents. Ein Tab, den Sie öffnen, steht zu Beginn unter Ihrer Kontrolle.

- **Take Control** wirkt sofort. Die Schaltfläche bricht die Aktion ab, die der Agent in diesem Moment ausführt, und der Agent erhält einen Fehler.
- **Hand Back** lässt Agents weiterarbeiten.
- **To:** wählt einen Agent aus. Dessen Befehle verwenden standardmäßig diesen Tab, und er erhält die Elemente, die Sie auswählen.

Während Sie die Seite steuern, kann ein Agent sie weiterhin lesen, Screenshots machen und den Tab aufzeichnen.

## Eine Frage zu einem Element stellen {#ask-about-an-element}

Zeigen Sie auf einen Teil der Seite, statt ihn zu beschreiben. Ein vollständiges Beispiel enthält die Seite [Auf ein Seitenelement zeigen und es korrigieren lassen](/docs/guides/fix-a-page-element/).

1. Klicken Sie in der Symbolleiste auf **Select Element** (ein Fadenkreuz) oder drücken Sie `⇧⌘E` / `Ctrl+Shift+E`. Wenn ein Agent den Tab steuert, übernimmt LeapMux für Sie die Kontrolle und gibt sie nach Ihrem Klick zurück.
2. Klicken Sie auf das Element auf der Seite. Tippen Sie auf einem Touchscreen auf das Element und dann auf **Use This Element**. Drücken Sie `Esc`, um abzubrechen.
3. Schreiben Sie Ihre Frage oder Ihren Auftrag in das Popover **Element** und wählen Sie den Agent unter **To:** aus.
4. Klicken Sie auf **Send**. Der Tab des Agents öffnet sich. Während der Agent arbeitet, ersetzen zwei andere Schaltflächen **Send**: **Queue** sendet das Element nach dem laufenden Durchgang, und **Steer** fügt es dem laufenden Durchgang hinzu.
5. Wenn Sie den Tab steuern, klicken Sie auf **Hand Back**, sobald der Agent die Seite benötigt.

{{< screenshot src="browser-pick-popover" alt="Das Popover Element über einer ausgewählten Schaltfläche Save. Es zeigt die Rolle und den Namen der Schaltfläche, ihre Quelldatei und Zeile, ein Bild der Schaltfläche, eine Notiz, das Menü To und die Schaltfläche Send." caption="Das Popover zeigt das Element, seine Quellzeile und ein Bild. Der Agent erhält all das zusammen mit Ihrer Notiz." >}}

Der Agent erhält außerdem die Adresse der Seite, die Stile und das HTML des Elements sowie die letzten Fehler. Das Bild erhält er nur, wenn er Bilder akzeptiert.

Um eine Frage zum Element zu stellen, ohne dem Agent eine Nachricht zu senden, klicken Sie oben im Popover auf **Ask in Side Chat…**. Das Popover schließt sich, und Ihre Notiz wird zur Frage. Ein [Nebenchat](/docs/agents/side-chats/) erhält das Bild nicht.

Für die Quellzeile ist ein Entwicklungs-Build der Seite erforderlich, und einige Frameworks benötigen ein Plugin. Siehe [Wann die Quellzeile erscheint](/docs/guides/fix-a-page-element/#when-the-source-line-appears).

## Die Anmeldung für einen Agent übernehmen {#sign-in-for-an-agent}

Ein Agent kann Sie um einen Schritt bitten, den er nicht ausführen kann, zum Beispiel eine Anmeldung oder ein Captcha.

{{< callout type="warning" >}}
**Ein Agent kann das Passwort lesen, das Sie senden.** LeapMux verbirgt Passwörter nur an einigen Stellen, zum Beispiel beim Text in einem Passwortfeld. Die Daten, die eine Anfrage sendet, verbirgt es nicht, und Ihre Anmeldeanfrage enthält oft Ihr Passwort. Ein Agent kann es lesen, auch während Sie den Tab steuern. Nachdem Sie den Tab zurückgegeben haben, nutzt der Agent die Website in Ihrem Namen und kann Ihre Sitzung lesen. Melden Sie sich nur mit einem Konto an, das Sie dem Agent anvertrauen, zum Beispiel mit einem Testkonto.
{{< /callout >}}

1. LeapMux benachrichtigt Sie, dass der Agent Sie bittet, einen Browser-Tab zu übernehmen. Öffnen Sie den Tab. Die Zeile über der Seite zeigt die Bitte des Agents.
2. Melden Sie sich auf der Seite an.
3. Klicken Sie auf **Hand Back**.

## Zusehen, aufzeichnen und speichern {#watch-record-and-save}

- **Activity** listet auf, was Agents in diesem Tab getan haben. Ihre eigenen Aktionen führt es nicht auf.
- **Record** zeichnet den Tab auf, bis Sie erneut auf die Schaltfläche klicken. Wenn Sie die Größe der Seite während einer Aufzeichnung ändern, behält die Aufzeichnung die Größe ihres ersten Bildes, mit schwarzen Balken. Öffnen Sie **Activity**, um eine Aufzeichnung abzuspielen. Die Aufzeichnungen eines Rechners teilen sich 500 MB. Wenn der Speicherplatz voll ist, löscht LeapMux alte Aufzeichnungen, zuerst die von Agents.
- **Downloads** erscheint, nachdem eine Seite eine Datei heruntergeladen hat. Wählen Sie eine Datei aus, um sie auf Ihrem Gerät zu speichern.
- **More** (`⋯`) speichert die Seite als [Artefakt](/docs/workspace/artifacts/): einen Screenshot, einen Bericht mit Screenshots in drei Größen oder einen Diagnosebericht. Der Diagnosebericht enthält einen Screenshot, die Konsolenfehler, die Anfragen und die Aktivität.

Wenn Sie den Browser-Tab schließen, löscht LeapMux dessen Aufzeichnungen und Downloads. Artefakte bleiben erhalten.

### In einem separaten Fenster zusehen {#watch-in-a-separate-window}

Wenn der Browser auf Ihrem eigenen Mac läuft, klicken Sie in der Symbolleiste auf **Open in Window**, um die Seite in einem eigenen Fenster zu sehen. Während ein Agent den Tab steuert, ignoriert das Fenster Ihre Eingaben. Um das Fenster auszublenden, klicken Sie auf **Hide Window**. Schließen Sie nicht das Fenster selbst, weil die Seite sonst neu geladen wird. Unter Linux und Windows gibt es dieses Fenster nicht.

## Die Seite in Ihrem eigenen Browser öffnen {#open-the-page-in-your-own-browser}

Wählen Sie in LeapMux Desktop **More** (`⋯`) → **Open in System Browser**. In der Web-App gibt es diesen Eintrag nicht.

Für die `localhost`-Seite eines Remote-Rechners öffnet LeapMux Desktop zuerst einen [Tunnel](/docs/machines/tunnels/). Der Tunnel bleibt offen, bis Sie ihn löschen. Wenn der Port der Seite auf Ihrem Computer belegt ist, verwendet der Tunnel einen anderen Port, und LeapMux teilt Ihnen mit, welchen. Eine Anmeldung, die den ursprünglichen Port erwartet, kann dann fehlschlagen.

## Das Netzwerk eines anderen Rechners verwenden {#use-the-network-of-another-machine}

Eine Seite verwendet normalerweise das Netzwerk des Rechners, auf dem der Browser läuft. Im Launcher können Sie beides trennen:

- **Run the browser on** ist der Rechner, auf dem der Browser läuft.
- **Reach the network of** ist der Rechner, dessen Netzwerk die Seite verwendet. `localhost` ist dieser Rechner.

Führen Sie den Browser zum Beispiel auf Ihrem Laptop aus und verwenden Sie das Netzwerk eines Build-Servers, auf dem kein Browser laufen kann. Um das Netzwerk später zu wechseln, öffnen Sie einen neuen Tab.

## Anmeldungen mit einem Profil behalten {#keep-sign-ins-with-a-profile}

Standardmäßig startet ein Browser-Tab mit einem leeren Profil und vergisst seine Anmeldungen, wenn der Browser stoppt. Um Cookies und Local Storage über Inaktivitätsstopps und Neustarts des Rechners hinweg zu behalten, wählen Sie ein **persistentes Profil**:

1. Klicken Sie auf **New Browser** (`⇧⌘B` / `Ctrl+Shift+B`), um den Browser-Launcher zu öffnen.
2. Wählen Sie unter **Browser profile** ein vorhandenes Profil aus oder klicken Sie auf **Manage Profiles…**, um Profile auf diesem Worker zu erstellen, umzubenennen oder zu löschen.
3. Klicken Sie auf **Open**.

{{< screenshot src="browser-profiles" alt="Der Dialog Manage Browser Profiles mit persistenten Profilen, deren Leerlaufstatus sowie den Schaltflächen Rename und Delete" caption="Erstellen, benennen oder löschen Sie persistente Browser-Profile auf diesem Worker." >}}

- **Immer nur ein Tab gleichzeitig:** Jedes Profil gehört auf seinem Worker immer nur zu einem Browser-Tab gleichzeitig. Öffnen Sie ein Profil nur, wenn kein anderer Tab es verwendet.
- **Auf dem Worker gespeichert:** LeapMux bewahrt das Profilverzeichnis auf dem Worker auf, dem das Profil gehört. Wenn der Browser stoppt oder der Worker neu startet, bleibt das Profil erhalten.
- **Löschen zum Bereinigen:** Klicken Sie in **Manage Profiles…** auf **Delete** (oder führen Sie `leapmux browser profile delete` aus), um das Profil und seine gespeicherten Browserdaten zu entfernen. Sie können ein Profil nicht löschen, solange ein Tab es verwendet.
- **Browsersymbolleiste:** Ein Tab mit einem persistenten Profil zeigt den Profilnamen in der Browsersymbolleiste neben der Adressleiste an.

## Wenn der Browser stoppt {#when-the-browser-stops}

Eine Seite läuft weiter, während Sie einen anderen Tab, einen anderen Workspace oder ein anderes Gerät verwenden. In diesen Fällen stoppt sie:

- **Auf diesem Rechner war 15 Minuten lang kein Browser-Tab in Gebrauch.** Ein Tab ist in Gebrauch, solange er auf einem Bildschirm zu sehen ist, solange er aufgezeichnet wird, solange sein separates Fenster offen ist und solange ein Agent einen Befehl darin ausführt.
- **Sie haben den Workspace archiviert.**
- **LeapMux wurde auf diesem Rechner neu gestartet.**

Wenn Sie den Tab wieder öffnen oder darin auf **Start Again** klicken, lädt LeapMux die letzte Adresse der aktuellen Seite. Bei einem temporären Tab sind die anderen Seiten, die Anmeldungen und nicht gespeicherter Text verloren. Bei einem Tab mit einem persistenten Profil stehen dessen Cookies und Local Storage wieder zur Verfügung, sobald der Browser erneut startet.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **„This Worker cannot run a browser“ (Dieser Worker kann keinen Browser ausführen):** Der Tab zeigt den Grund. Wenn ein Befehl das Problem löst, zeigt der Tab auch diesen Befehl. Klicken Sie auf **Run in Terminal**, um den Befehl auf diesem Worker auszuführen, oder auf **Copy**, um ihn selbst auszuführen. Das Terminal öffnet sich in einem schwebenden Fenster neben dem Tab, und der Tab prüft automatisch erneut, sobald der Befehl beendet ist. Auf einem Smartphone öffnet sich das Terminal in derselben Kachel, und der Tab prüft erneut, wenn Sie zu ihm zurückkehren. Siehe [Browser auf einem Worker](/docs/self-hosting/worker-browser/).
- **Das Bild der Seite ändert sich nicht mehr:** Wählen Sie **More** (`⋯`) → **Reload Session**, um den Tab wieder mit dem Browser zu verbinden.
- **Die Seite ist abgestürzt:** LeapMux öffnet die Seite wieder. Wenn sie erneut abstürzt, bevor sie geladen ist, öffnen Sie eine neue Seite mit **Pages** → **New Page**.
- **„at most 16 browser tabs run at once on this Worker“ (auf diesem Worker laufen höchstens 16 Browser-Tabs gleichzeitig):** Schließen Sie Browser-Tabs, die Sie nicht benötigen. Auch ein Tab, dessen Browser gestoppt ist, zählt mit, bis Sie ihn schließen.
- **Das Adressfeld und die Schaltflächen sind deaktiviert:** Ein Agent steuert den Tab. Klicken Sie auf **Take Control**. Heben Sie bei einem archivierten Workspace zuerst die Archivierung auf.

## Verwandte Seiten {#related}

- [Den Browser einem Agent überlassen](/docs/cli/agent-browser/): die Befehle und was ein Agent lesen kann.
- [Auf ein Seitenelement zeigen und es korrigieren lassen](/docs/guides/fix-a-page-element/): ein Beispiel von Anfang bis Ende.
- [Artefakte](/docs/workspace/artifacts/): Bewahren Sie einen Screenshot auf, vergleichen und zitieren Sie ihn.
