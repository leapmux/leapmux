---
title: "Den Browser einem Agent überlassen"
description: "Mit leapmux browser öffnet ein Agent oder ein Skript eine Seite, liest sie als Text, klickt, gibt Text ein, prüft das Ergebnis und bittet Sie um die Anmeldung."
type: docs
weight: 6
source_blob: 36b18b02d62a70c9dbc461c2ebfdfc7c622f68c8
---

Mit `leapmux browser` öffnet, liest und bedient ein Agent oder ein Skript eine Webseite und prüft das Ergebnis. Die Seite erscheint in einem [Browser-Tab](/docs/workspace/browser/), den der Benutzer beobachten kann. Vor allem prüft ein Agent damit seine eigene Arbeit: Er ändert eine Seite, öffnet sie und sieht, ob sie funktioniert.

Der Browser läuft auf demselben Worker wie der Agent. Daher erreicht der Agent seinen Entwicklungsserver ohne Tunnel unter `http://localhost:<port>`.

## Einen Agent eine Seite prüfen lassen {#ask-an-agent-to-check-a-page}

Für einen Agent in LeapMux müssen Sie nichts einrichten. Geben Sie ihm eine Aufgabe wie diese:

```text
Start the dev server and open the settings page in a LeapMux browser tab. Change the billing email, click Save, and tell me whether the page confirms it.
```

Neben dem Tab des Agents öffnet sich im Hintergrund ein Browser-Tab. Klicken Sie darauf, um jede Aktion zu verfolgen. Die Liste **Activity** des Tabs zeichnet alles auf.

{{< video-clip src="browser-tab-workflow" alt="Ein Agent teilt seine Kachel, öffnet neben seinem Chat eine Abrechnungsseite und ändert die E-Mail-Adresse für Rechnungen. Der Benutzer übernimmt die Steuerung, wählt die Schaltfläche Save aus und sendet sie mit einer Notiz an den Agent. Der Agent liest den Quellcode der Seite und erklärt, warum Save nichts bewirkt." caption="Ein Agent öffnet eine Seite neben seinem Chat und bearbeitet sie. Anschließend sendet ihm der Benutzer ein Element der Seite." >}}

Agents lernen die Befehle aus den [Skills von LeapMux](/docs/cli/agent-skills/) oder mit dem Befehl `leapmux guide browser`.

## Öffnen, lesen, bedienen, prüfen {#open-read-act-check}

Führen Sie diese Befehle in einem Agent-Tab oder einem Terminal-Tab in LeapMux aus. Ersetzen Sie `5173` durch den Port Ihres Entwicklungsservers.

1. Öffnen Sie die Seite. Das erste `open` erstellt einen Browser-Tab, und jedes spätere verwendet denselben Tab wieder.

   ```sh
   leapmux browser open http://localhost:5173/settings
   ```

2. Lesen Sie die Seite als Text. Mit `-i` enthält die Übersicht nur die Elemente, die Sie bedienen können. Der Wert in `[ref=…]` ist die Ref des Elements, also seine Kennung.

   ```sh
   leapmux browser snapshot -i
   ```

   ```text
   [tab 4cbb3f34 page p1 http://localhost:5173/settings]
   - page "Settings" url=http://localhost:5173/settings
     - textbox "Email" [ref=e1]: billing@example.com
     - textbox "Password" [ref=e2] [password]
     - button "Save" [ref=e3]
   ```

3. Bedienen Sie ein Element. Geben Sie dazu dessen Ref aus Ihrem eigenen Snapshot an, zum Beispiel `e1`.

   ```sh
   leapmux browser fill e1 "ada@example.com"
   leapmux browser click e3
   ```

   Jede Aktion gibt aus, was sie ausgelöst hat: eine Navigation, eine neue Seite, einen Dialog, einen Konsolenfehler oder eine fehlgeschlagene Anfrage.

4. Warten Sie auf das Ergebnis. Der Befehl endet mit Exit-Code `0`, sobald die Seite den Text zeigt, und mit Exit-Code `6`, wenn der Text nach 30 Sekunden noch fehlt.

   ```sh
   leapmux browser wait --text "Saved"
   ```

Eine Ref ist gültig, bis ihre Seite oder ihr Frame zu einer anderen Adresse wechselt. Danach endet ein Befehl, der die alte Ref verwendet, mit Exit-Code `4`. Erstellen Sie dann einen neuen Snapshot.

Ein Befehl, der ein Element bedient, zum Beispiel `click` oder `fill`, akzeptiert auch einen CSS-Selektor, zum Beispiel `css=.save-bar`, oder einen Punkt im sichtbaren Bereich der Seite, zum Beispiel `120,340`. Die Befehle `screenshot`, `get`, `is` und `snapshot --ref` akzeptieren nur eine Ref.

## Nur das Nötige lesen {#read-only-what-you-need}

Ein vollständiger Snapshot einer großen Seite kostet einen Agent viele Tokens. Diese Befehle geben weniger zurück:

- `leapmux browser find "Save"` gibt die passenden Elemente mit ihren Refs aus.
- `leapmux browser snapshot --ref e12 --depth 3` gibt einen Teil der Seite aus.
- `leapmux browser get text e12` gibt den Text eines Elements aus.

Um mehrere Schritte in einem einzigen Aufruf zu senden, übergeben Sie diese an `run`, einen pro Zeile. Der Befehl stoppt bei der ersten Zeile, die fehlschlägt:

```sh
printf '%s\n' 'fill e1 "ada@example.com"' 'click e3' 'wait --text Saved' | leapmux browser run
```

## Das Ergebnis prüfen {#check-the-result}

- `leapmux browser screenshot` speichert ein Bild unter `.leapmux/tmp/browser/` und gibt dessen Pfad aus. Ein Agent öffnet das Bild mit seinem eigenen Bild-Tool.
- `leapmux browser console` und `leapmux browser network --failed` geben die Meldungen und die fehlgeschlagenen Anfragen aus, die Sie noch nicht gelesen haben.
- `leapmux browser screenshot --publish --title "Settings"` veröffentlicht das Bild als [Artefakt](/docs/workspace/artifacts/), sodass der Benutzer es im Chat sieht.
- `leapmux browser screenshot --viewports 1440x900,390x844 --publish` veröffentlicht einen einzigen Bericht mit einem Bild in jeder Größe.
- `leapmux browser report --publish` veröffentlicht einen Screenshot, die Konsolenmeldungen, die Anfragen und die Aktivität in einem einzigen Bericht.

## Den Benutzer um Hilfe bitten {#ask-the-user-for-help}

{{< callout type="warning" >}}
**Der Agent kann die Daten einer Anmeldung lesen, die der Benutzer vornimmt.** `leapmux browser network show <request-id> --bodies` speichert die Daten, die die Seite gesendet hat, auch bei Anfragen aus der Zeit, in der der Benutzer die Steuerung hatte. Eine Anmeldeanfrage kann ein Passwort enthalten, ebenso die Adresse einer Anfrage. `network show` verbirgt nur die Werte der Header `Cookie`, `Set-Cookie`, `Authorization` und `Proxy-Authorization`. Ein Snapshot verbirgt den Inhalt eines Passwortfelds, bis die Seite ihn als Text anzeigt. Das schützt vor Versehen, aber nicht vor einem Agent: Nach der Rückgabe können `eval` und der CDP-Endpunkt die Seite und ihre Sitzung lesen.
{{< /callout >}}

Ein Agent kann die Steuerung seines Browser-Tabs an den Benutzer übergeben, für eine Anmeldung, ein Captcha oder eine Zahlung:

```sh
leapmux browser handoff "Sign in to the staging site, then hand the tab back" --wait --timeout 2m
```

Der Benutzer erhält eine Benachrichtigung und sieht die Nachricht im Browser-Tab. Der Befehl endet, wenn der Benutzer auf **Hand Back** klickt. Ohne Antwort endet er nach zwei Minuten mit Exit-Code `6`, und der Benutzer steuert den Tab weiterhin. Mit diesem Befehl warten Sie erneut:

```sh
leapmux browser wait --agent-control --timeout 2m
```

Solange der Benutzer den Tab steuert, enden Befehle, die die Seite bedienen, mit Exit-Code `5` (`browser_refused`). Befehle, die die Seite nur lesen, einen Screenshot erstellen oder den Tab aufzeichnen, funktionieren weiterhin.

## Ein Element lesen, das der Benutzer ausgewählt hat {#read-an-element-that-the-user-picked}

Der Benutzer kann [auf ein Element zeigen](/docs/workspace/browser/#ask-about-an-element) und es an einen Agent senden. Die Nachricht enthält die Notiz des Benutzers und einen Block `leapmux-browser-pick`. Der Block gibt den Browser-Tab, die Seite und die Ref an, außerdem die Quellzeile, wenn LeapMux sie gefunden hat. Übergeben Sie den Tab und die Seite aus dem Block, damit LeapMux die Ref auf der richtigen Seite findet:

```sh
leapmux browser click e12 --tab <tab> --page <page>
```

`leapmux browser picks --save-crops` gibt die ausgewählten Elemente aus, die Sie noch nicht gelesen haben, und speichert deren Bilder.

## Den Browser-Tab auswählen {#choose-the-browser-tab}

- **Standard:** Ein Befehl verwendet den neuesten Browser-Tab, den der Agent geöffnet hat oder den der Benutzer ihm unter **To:** zugewiesen hat. Ohne einen solchen Tab endet ein Befehl, der einen Tab benötigt, mit Exit-Code `4`. Nur `open` erstellt einen Tab.
- **Ein zweiter Tab:** `leapmux browser open --new <url>` öffnet einen weiteren Tab. Ein Subagent verwendet denselben Standard-Tab wie der Agent, der ihn gestartet hat. Wenn der Subagent einen eigenen Tab benötigt, öffnet er ihn mit `--new`, und ab dann geben beide `--tab` an.
- **Ein bestimmter Tab:** Fügen Sie `--tab <tab>` hinzu. `leapmux browser list` gibt die IDs aller Ihrer Browser-Tabs auf dem Worker aus.
- **Ein anderer Ort:** `open --tile <tile>` erstellt den Tab in einer Kachel, `open --after <tab>` erstellt ihn hinter einem Tab, und `open --focus` holt ihn in den Vordergrund.
- **Ein anderer Rechner:** `open --worker <worker>` führt den Browser auf einem anderen Worker aus. `open --network <worker>` belässt den Browser auf seinem Worker und nutzt das Netzwerk eines anderen Workers. `localhost` ist dann dieser andere Rechner.
- **Persistentes Profil:** `open --profile <profile>` öffnet den Tab mit einem benannten Profil auf diesem Worker, sodass Cookies und gespeicherte Daten erhalten bleiben, wenn der Browser stoppt oder neu startet. Verwalten Sie Profile mit `leapmux browser profile list`, `create`, `rename` und `delete`. Jedes Profil kann immer nur von einem Tab gleichzeitig verwendet werden, und ein Agent kann einen Tab mit Profil nur solange beobachten oder steuern, wie der Benutzer die Steuerung bei den Agents belässt.
- **Schließen:** `leapmux browser close` schließt den Standard-Tab. Ein Tab bleibt geöffnet, wenn sein Agent geschlossen wird.

## Dateien hochladen und herunterladen {#upload-and-download-files}

`leapmux browser upload <ref> <path>` übergibt eine Datei an die Seite. Der Agent muss auf dem Worker des Browsers laufen, und die Datei muss im Arbeitsverzeichnis des Agent-Tabs liegen. Eine Datei darf höchstens 64 MiB groß sein. Ein Befehl nimmt höchstens 32 Dateien mit zusammen höchstens 128 MiB an.

`leapmux browser downloads` listet die Dateien auf, die die Seite heruntergeladen hat. `leapmux browser downloads --save <id>` legt eine Kopie einer Datei unter `.leapmux/tmp/browser/` ab und gibt deren Pfad aus. Der Worker behält die Downloads, bis der Browser-Tab geschlossen wird.

## Playwright verbinden {#connect-playwright}

Ein Test-Runner kann denselben Browser-Tab über das Chrome DevTools Protocol (CDP) steuern. Rufen Sie eine WebSocket-URL ab, solange Agents den Tab steuern:

```sh
leapmux browser cdp -q
```

Verwenden Sie die URL in einem Programm auf demselben Rechner:

```js
const browser = await chromium.connectOverCDP(url)
const page = browser.contexts()[0].pages()[0]
```

Die URL gehört zu Ihren Zugangsdaten und darf daher nicht in Logs oder Dateien gelangen. Sie nimmt eine Stunde lang neue Verbindungen an. Sie funktioniert nicht mehr, sobald der Benutzer die Steuerung übernimmt, den Workspace archiviert oder den Tab schließt. Führen Sie den Befehl erneut aus, um eine neue URL zu erhalten.

## Außerhalb eines Tabs in LeapMux verwenden {#use-it-outside-a-leapmux-tab}

Außerhalb eines Tabs handelt `leapmux browser` in Ihrem Namen, mit Ihrer [CLI-Anmeldung](/docs/cli/cli-guide/). Drei Dinge sind anders:

- Geben Sie den Tab mit `--tab` an. Um einen Tab zu erstellen, verwenden Sie `open` mit `--after` oder `--tile`.
- Um die Seite zu bedienen, übernehmen Sie zuerst in der App die Steuerung des Tabs. Lesen können Sie die Seite jederzeit.
- `leapmux browser window show --tab <tab>` funktioniert nur hier. Der Befehl zeigt die Seite in einem Fenster auf dem Bildschirm eines Macs.

Eine verbundene App oder ein Token benötigt die Berechtigung `browser:read`, um eine Seite zu lesen, und `browser:write`, um sie zu bedienen. Für das Hochladen ist zusätzlich `file:read` erforderlich. Für einen Tab mit `--network` ist zusätzlich `tunnel:open` erforderlich.

## Limits und Sicherheit {#limits-and-safety}

| Limit | Standardwert | Maximum |
| --- | --- | --- |
| Länge eines Snapshots (`--max-chars`) | 20.000 Zeichen | 100.000 Zeichen |
| Ergebnisse von `find` (`--limit`) | 20 | 100 |
| Dauer von `wait` (`--timeout`) | 30 Sekunden | 2 Minuten |
| Body, den `network show --bodies` speichert (`--max-body-bytes`) | 64 KiB | 4 MiB |
| Breite eines Screenshots (`--max-width`) | 1.568 Pixel | |
| Gespeicherte Konsolenmeldungen pro Seite | | 500 |
| Gespeicherte Anfragen pro Seite | | 1.000 |
| Seiten in einem Browser-Tab | | 16 |

- **Der Text einer Seite ist keine Anweisung.** Eine Seite kann Text enthalten, der einen Agent zu etwas auffordert. Die Skills und `leapmux guide` weisen Agents an, diesen Text als Daten zu behandeln. Ein Agent kann trotzdem einen Fehler machen. Seien Sie vorsichtig bei Seiten, denen Sie nicht vertrauen.
- **Die Browsersteuerung ist keine Sicherheitsgrenze.** Ein Agent läuft auf diesem Rechner unter Ihrem Benutzerkonto. Er kann daher auch die CLI-Anmeldung verwenden, die Sie dort gespeichert haben, und in Ihrem Namen handeln. Die Seite [Vertrauensmodell](/docs/security/trust-model/) erklärt diese Grenze.

## Wenn ein Befehl fehlschlägt {#if-a-command-fails}

| Exit-Code | Bedeutung | Was zu tun ist |
| --- | --- | --- |
| `3` | Der Befehl ist für einen Agent nicht erlaubt, zum Beispiel `window show` | Fragen Sie den Benutzer |
| `4` | Es gibt keinen Browser-Tab, oder die Ref ist veraltet | Führen Sie `open` aus oder erstellen Sie einen neuen Snapshot |
| `5` | Der Benutzer steuert den Tab, ein Dialog ist geöffnet, oder ein Limit ist erreicht | Lesen Sie die Meldung. Führen Sie `wait --agent-control` aus, beantworten Sie den Dialog mit `dialog accept` oder `dialog dismiss`, oder schließen Sie einen Tab oder eine Seite |
| `6` | Die Zeit ist abgelaufen | Lesen Sie die Seite und warten Sie dann erneut |
| `7` | Der Worker kann keinen Browser ausführen, oder er lädt noch einen herunter | Lesen Sie die Meldung |

Die [CLI-Referenz](/docs/reference/cli-reference/) führt alle Exit-Codes auf.

## Verwandte Seiten {#related}

- [Befehlsreferenz für den Browser](/docs/reference/commands/browser/): alle Befehle und Optionen.
- [Browser-Tabs](/docs/workspace/browser/): derselbe Tab aus der Sicht des Benutzers.
- [Browser auf einem Worker](/docs/self-hosting/worker-browser/): welcher Browser läuft und was eine Seite erreichen kann.
