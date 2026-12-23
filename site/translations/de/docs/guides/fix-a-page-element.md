---
title: "Auf ein Seitenelement zeigen und es korrigieren lassen"
description: "Öffnen Sie Ihren Entwicklungsserver neben einem Agent, klicken Sie auf das fehlerhafte Element und senden Sie es mit Notiz, Quellzeile und Bild an den Agent."
type: docs
weight: 3
source_blob: 223f1f250e527916a09b8860d0e471bd6730ff15
---

Sie sehen auf Ihrer Seite eine Schaltfläche, die nicht funktioniert, und wissen nicht, welche Datei sie erzeugt. Diese Anleitung zeigt, wie Sie auf die Schaltfläche klicken und sie an einen Agent senden. Der Agent erhält das Element, ein Bild davon und in den meisten Fällen die Quelldatei und die Zeile.

## Bevor Sie beginnen {#before-you-begin}

- Ein Webprojekt, das einen Entwicklungsserver startet, zum Beispiel mit `npm run dev`.
- Ein Agent im Ordner dieses Projekts. Siehe [Einen Agent starten](/docs/agents/start-an-agent/).

## Das Element an den Agent senden {#send-the-element-to-the-agent}

1. Klicken Sie in der Tab-Leiste auf **New Terminal**, öffnen Sie das Terminal im Ordner des Projekts und starten Sie den Entwicklungsserver. Notieren Sie seinen Port, zum Beispiel `5173`.
2. Klicken Sie in der Tab-Leiste auf **New Browser**, oder drücken Sie `⇧⌘B` / `Ctrl+Shift+B`. Geben Sie den Port in **URL** ein und klicken Sie auf **Open**. Ihre Seite erscheint. Der Browser läuft auf dem Rechner Ihres Agents, daher funktioniert das auch mit einem Remote-Rechner.
3. Klicken Sie in der Symbolleiste auf das Symbol **Select Element**, oder drücken Sie `⇧⌘E` / `Ctrl+Shift+E`.
4. Klicken Sie auf das fehlerhafte Element. Das Popover **Element** öffnet sich und zeigt den Namen, die Quellzeile und ein Bild des Elements.
5. Beschreiben Sie den Fehler, zum Beispiel:

   ```text
   Save does nothing after I change the billing email. Find the reason and correct it.
   ```

6. Wählen Sie im Menü **To:** Ihren Agent aus und klicken Sie auf **Send**. Der Tab des Agents öffnet sich, und der Agent beginnt zu arbeiten. Wenn er bereits arbeitet, wählen Sie **Queue**, um das Element nach dem Durchgang zu senden, oder **Steer**, um es dem laufenden Durchgang hinzuzufügen.

{{< screenshot src="browser-pick-popover" alt="Das Popover Element über einer Schaltfläche Save. Es zeigt den Namen der Schaltfläche, die Quellzeile src/SaveBar.tsx:8, ein Bild der Schaltfläche, eine Notiz, das Menü To und die Schaltfläche Send." caption="Der Agent erhält das Element, seine Quellzeile, das Bild und Ihre Notiz." >}}

## Die Korrektur prüfen {#check-the-correction}

1. Gehen Sie zurück zum Browser-Tab. Die meisten Entwicklungsserver laden die Seite neu, wenn sich eine Datei ändert. Wenn Ihrer das nicht tut, klicken Sie auf **Reload**.
2. Probieren Sie das Element noch einmal aus. Wenn es weiterhin fehlerhaft ist, wählen Sie es erneut aus und sagen Sie dem Agent, was Sie jetzt sehen.
3. Wenn der Agent die Seite selbst testen soll, klicken Sie auf **Hand Back**. Die Zeile über der Seite lautet dann **Agents control this browser**. Bitten Sie den Agent, auf das Element zu klicken und das Ergebnis zu melden.

## Alles dem Agent überlassen {#let-the-agent-do-all-of-it}

Ein Agent mit den [Agent Skills](/docs/cli/agent-skills/) kann die Seite öffnen, das Problem finden und seine eigene Korrektur prüfen. Senden Sie ihm diese Nachricht:

```text
/leapmux Start the dev server, and open it in a browser tab of LeapMux. Change the billing email and click Save. Find out why nothing happens, correct it, and check the page again.
```

## Über die Befehlszeile {#from-the-command-line}

Führen Sie diese Befehle in einem Terminal-Tab von LeapMux aus. Ersetzen Sie `5173` durch Ihren Port. Der erste Befehl öffnet die Seite in einem neuen Browser-Tab:

```sh
leapmux browser open http://localhost:5173 --focus
```

Wählen Sie in diesem Tab ein Element aus, wie in den Schritten 3 und 4. Wenn die Zeile über der Seite angibt, dass Agents den Browser steuern, übernimmt LeapMux für die Auswahl die Steuerung. Gehen Sie dann zurück zum Terminal-Tab. Dieser Befehl gibt Ihre Auswahl aus und speichert das Bild in einer Datei:

```sh
leapmux browser picks --all --save-crops
```

Die Seite [Den Browser einem Agent überlassen](/docs/cli/agent-browser/) führt die Befehle auf, mit denen ein Agent auf einer Seite klickt und tippt und die Seite prüft.

## Wann die Quellzeile erscheint {#when-the-source-line-appears}

LeapMux liest die Quelldatei und die Zeile aus dem Entwicklungs-Build der Seite:

- **React und Svelte:** Es ist keine Einrichtung nötig.
- **Vue:** LeapMux zeigt die Datei. Wenn Sie auch die Zeile sehen möchten, fügen Sie `vite-plugin-vue-inspector` hinzu.
- **Solid:** Fügen Sie `solid-devtools` hinzu.
- **Jede andere Seite:** Versehen Sie das Element oder ein umgebendes Element mit einem Attribut wie `data-source-loc="src/SaveBar.tsx:8"`.

Die Datei muss im Ordner des Browser-Tabs liegen und darf nicht in `node_modules` liegen. Das Zeichen `≈` vor der Datei bedeutet, dass die Zeile veraltet sein kann.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **Das Popover zeigt keine Quellzeile:** Die Seite ist kein Entwicklungs-Build, oder ihr Framework [benötigt ein Plugin](#when-the-source-line-appears). Der Agent kann das Element trotzdem anhand seines Namens und seines HTML-Codes finden.
- **Die Seite öffnet sich nicht:** Stellen Sie sicher, dass der Entwicklungsserver auf demselben Rechner läuft wie der Browser. Lassen Sie **URL** leer und klicken Sie auf **Open**, um die Server auf diesem Rechner zu sehen.
- **Die Seite reagiert nicht auf Ihre Klicks:** Ein Agent steuert sie. Klicken Sie auf **Take Control**.

## Nächste Schritte {#next-steps}

- [Eine Änderung prüfen und Kommentare senden](/docs/guides/review-a-change/): Lesen Sie die Korrektur, bevor Sie sie committen.
- [Browser-Tabs](/docs/workspace/browser/): Melden Sie sich an, testen Sie ein Layout für Smartphones und zeichnen Sie einen Tab auf.
