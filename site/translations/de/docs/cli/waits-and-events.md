---
title: "Auf Agents, Terminals und Ereignisse warten"
description: "Setzen Sie ein Skript fort, wenn ein Agent antwortet, etwas fragt oder fertig ist, ein Terminalbefehl endet oder ein Ereignis in Ihren Workspaces eintritt."
type: docs
weight: 3
source_blob: 3166896104ddb330e24fae17bc949c17e8e27cb9
---

Ein Skript muss oft warten: auf die Antwort eines Agents, auf das Ende eines Builds oder auf eine Frage. Die Befehle auf dieser Seite warten ohne eine Schleife mit `sleep`, weil LeapMux dem Befehl mitteilt, wenn etwas geschieht.

| Sie warten auf | Befehl |
| --- | --- |
| Die Antwort auf eine einzelne Nachricht | [`leapmux agent send --wait`](#ask-an-agent-and-wait-for-the-reply) |
| Mehrere Agents, die gleichzeitig arbeiten | [`leapmux agent wait`](#wait-for-several-agents) |
| Ein Programm in einem Terminal-Tab | [`leapmux terminal wait`](#wait-for-a-terminal) |
| Ein Programm ohne Terminal und seinen Exit-Code | [`leapmux worker exec`](/docs/cli/remote-commands/) |
| Ein beliebiges Ereignis in Ihren Workspaces | [`leapmux events`](#follow-events) |

Die Beispiele laufen in einem Tab in LeapMux. In Ihrem eigenen Terminal [legen Sie zuerst fest, wo sich neue Tabs öffnen](/docs/cli/cli-guide/#where-a-new-tab-opens). Ersetzen Sie `npm test` durch den Befehl Ihres Projekts.

## Einen Agent fragen und auf die Antwort warten {#ask-an-agent-and-wait-for-the-reply}

1. Starten Sie einen Agent und speichern Sie seine ID:

   ```sh
   A=$(leapmux agent open --provider claude -q)
   ```

2. Senden Sie eine Nachricht und warten Sie:

   ```sh
   leapmux agent send "$A" "Run npm test. Which tests fail, and why?" --wait --timeout 10m
   ```

Wenn der Agent beim Senden der Nachricht bereits arbeitet, wartet die Nachricht in der Warteschlange, bis der laufende Durchgang endet. Der Befehl gibt die letzte Antwort des Agents aus. Mit `--all` gibt er jede Antwort aus. Geben Sie immer ein `--timeout` an, denn sonst wartet der Befehl ohne Zeitlimit.

Der Exit-Code teilt dem Skript mit, was geschehen ist:

| Exit-Code | Was geschehen ist | Was zu tun ist |
| --- | --- | --- |
| 0 | Der Agent hat seinen Durchgang beendet, und die Antwort steht in der Standardausgabe. | Fahren Sie fort. |
| 5 | Der Agent wartete bereits auf eine Antwort. Daher hat der Befehl Ihre Nachricht nicht gesendet. | Antworten Sie dem Agent und senden Sie die Nachricht erneut. |
| 6 | Die Zeit ist abgelaufen, der Agent fragt Sie etwas, oder sein Durchgang ist fehlgeschlagen. | Senden Sie die Nachricht nicht erneut. Sehen Sie sich `leapmux agent requests "$A"` und `leapmux agent messages "$A"` an. |

`leapmux agent open --wait "Run npm test."` erledigt beide Schritte in einem Befehl. Mit `-q` gibt der Befehl nach dem Ende des Wartens die ID des Agents statt der Antwort aus.

### Die Antwort als JSON abrufen {#get-the-reply-as-json}

Ein Skript kann sich nicht auf Freitext verlassen. Geben Sie dem Befehl ein [JSON Schema](https://json-schema.org/), und er akzeptiert nur eine Antwort, die dazu passt:

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/tests.schema.json" <<'JSON'
{
  "type": "object",
  "required": ["passed", "failures"],
  "properties": {
    "passed": { "type": "boolean" },
    "failures": { "type": "array", "items": { "type": "string" } }
  }
}
JSON

leapmux agent send "$A" "Run npm test, and report the result." \
  --wait --timeout 10m --output-schema "$LEAPMUX_DIR/tmp/tests.schema.json" \
  > "$LEAPMUX_DIR/tmp/tests.json" &&
  jq -r '.failures[]' "$LEAPMUX_DIR/tmp/tests.json"
```

Wenn eine Antwort nicht passt, sendet der Befehl die Fehler an den Agent und wartet auf eine neue Antwort, höchstens zweimal. `--schema-retries` ändert diese Anzahl auf höchstens 10. Wenn keine Antwort passt, endet der Befehl mit Exit-Code 6.

`$LEAPMUX_DIR` ist [ein Ordner für solche Dateien](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir), den LeapMux in jedem Tab festlegt.

## Auf mehrere Agents warten {#wait-for-several-agents}

Starten Sie die Agents mit ihren Aufgaben und warten Sie auf den ersten, der Sie braucht:

```sh
A=$(leapmux agent open --provider claude --message "Fix the failing login test" -q)
B=$(leapmux agent open --provider codex --message "Update docs/login.md" -q)
leapmux agent wait "$A" "$B" --any --timeout 30m
```

```text
AGENT     STATE             REACHED  REASON   REQUESTS
87a19d5f  waiting_for_user  true     request  3kQ9xZ1b
5c2e0b91  working           false    -        -
```

Sehen Sie sich in jeder Zeile mit `true` die Spalte **REASON** an:

- **`idle`:** Der Agent ist fertig. Lesen Sie seine Antwort mit `leapmux agent messages <agent>` und lassen Sie ihn beim nächsten Warten weg.
- **`request`** oder **`waiting_for_user`:** Der Agent fragt Sie etwas. Zeigen Sie die Frage mit `leapmux agent requests <agent>` an. Beantworten Sie die Frage mit `leapmux agent approve`, `leapmux agent deny` oder `leapmux agent answer` und warten Sie erneut. Solange Sie nicht antworten, endet das nächste Warten wegen derselben Anfrage sofort.

Ohne `--any` wartet der Befehl, bis jeder Agent einen dieser Zustände erreicht hat. Um nur auf einen einzigen Zustand zu warten, fügen Sie `--until` hinzu, zum Beispiel `--until idle`. [`leapmux agent wait`](/docs/reference/commands/agents/#leapmux-agent-wait) führt die Zustände auf.

In einem Agent-Tab wartet `leapmux agent wait children` auf alle Agents, die dieser Agent gestartet hat. Ein Agent kann nicht auf sich selbst warten.

## Auf ein Terminal warten {#wait-for-a-terminal}

Verwenden Sie einen Terminal-Tab, wenn Sie das Programm beobachten möchten oder wenn das Programm einen Bildschirm benötigt. Öffnen Sie zuerst einen:

```sh
T=$(leapmux terminal open -q)
```

Jeder der folgenden Wartebefehle endet mit Exit-Code 6, wenn sein `--timeout` vorher abläuft.

### Auf eine Textzeile warten {#wait-for-a-line-of-text}

Dieser Befehl startet einen Entwicklungsserver und endet, sobald eine Zeile `Local:` enthält. Der Server läuft weiter:

```sh
leapmux terminal run "$T" 'npm run dev' --wait --text 'Local:' --timeout 1m
```

Berücksichtigt wird nur die Ausgabe, die auf Ihren Befehl folgt. Der Text, den das Terminal vorher gezeigt hat, und die Befehlszeile selbst werden übersprungen. Daher können Sie denselben Befehl erneut ausführen oder jeden Befehl mit derselben Markierung beenden, zum Beispiel mit `echo DONE`. `--regex` erwartet ein Muster, zum Beispiel `'^Local:'`.

Wenn im Terminal noch ein anderes Programm läuft, zählt auch dessen Ausgabe.

Um auch den Text zu berücksichtigen, den ein Terminal bereits zeigt, verwenden Sie `leapmux terminal wait "$T" --text 'Local:'`.

### Auf das Ende eines Programms warten {#wait-for-the-end-of-a-program}

Der Befehl muss die Shell mit `exit` beenden. Der Wartebefehl gibt dann den Exit-Code des Programms aus:

```sh
T2=$(leapmux terminal open --command 'npm test; exit' -q)
CODE=$(leapmux terminal wait "$T2" --exit --timeout 15m)
echo "npm test ended with ${CODE:-unknown}"
leapmux terminal close "$T2" --worktree keep
```

Der Exit-Code von `terminal wait` selbst ist 0, wenn die Shell beendet wurde, auch wenn die Tests fehlgeschlagen sind. Ein Skript muss daher `$CODE` prüfen. Wenn Sie keinen Tab benötigen, verwenden Sie [`leapmux worker exec`](/docs/cli/remote-commands/#run-a-program). Dieser Befehl gibt den Exit-Code des Programms zurück.

### Warten, bis sich der Bildschirm ändert {#wait-until-the-screen-changes}

Verwenden Sie dies für ein Programm, das Sie mit einzelnen Tasten steuern. Dieses Beispiel gibt `h` ein. Damit zeigen viele Entwicklungsserver ihre Hilfe an. Der Offset stellt sicher, dass Sie keine Ausgabe verpassen, die vor dem Beginn des Wartens erscheint:

```sh
OFFSET=$(leapmux terminal read "$T" --json | jq -r .data.screen_end_offset)
leapmux terminal send "$T" "h" --key enter
leapmux terminal wait "$T" --change --after-offset "$OFFSET" --timeout 30s
```

## Ereignisse verfolgen {#follow-events}

`leapmux events` gibt für jedes Ereignis eine Zeile aus: Ein Tab öffnet sich, ein Agent beendet seinen Durchgang oder stellt eine Frage, ein Programm in einem Terminal endet. Der Befehl läuft, bis Sie `Ctrl+C` drücken.

```sh
leapmux events --kind agent.turn_end,agent.request
```

- `--kind` wählt Ereignisse nach ihrem Namen aus oder eine ganze Gruppe wie `agent`, `terminal` oder `automation` (`automation.created`, `automation.run_started`, `automation.run_ended`, `automation.check_failed`, `automation.condition_failed`). [`leapmux events`](/docs/reference/commands/workers-and-events/#leapmux-events) führt alle auf.
- `--workspace` beschränkt die Ereignisse auf einen einzelnen Workspace, der auch archiviert sein kann. `--tab` beschränkt sie auf einen einzelnen Tab.
- `--limit 1` beendet den Befehl nach dem ersten Ereignis, das `--kind` auswählt, und `--timeout` beendet ihn nach einer bestimmten Zeit.
- `--json` gibt für jedes Ereignis eine Zeile JSON aus. Die Felder stehen in `.data`, zum Beispiel `.data.kind`, `.data.tab_id` und `.data.summary`.
- Ereignisse mit einem Namen wie `stream.ready` oder `stream.gap` betreffen die Verbindung selbst. Mit `--kind` gehen sie an die Standardfehlerausgabe, sodass Ihr Skript nur die Ereignisse liest, die es ausgewählt hat.

`leapmux events` zeigt nur Änderungen. Um den aktuellen Zustand zu lesen, verwenden Sie `leapmux tree` oder `leapmux agent list`.

### Nach einer Unterbrechung fortfahren {#continue-after-an-interruption}

Mit `--checkpoint` speichert der Befehl seine Position in einer Datei. Der nächste Aufruf mit derselben Datei und demselben `--kind` beginnt dort und gibt aus, was in der Zwischenzeit geschehen ist:

```sh
leapmux events --kind agent.request --json \
  --checkpoint "${LEAPMUX_DIR:?}/tmp/requests.json"
```

- Fügen Sie `--snapshot` hinzu, um die verpassten Ereignisse auszugeben und den Befehl danach zu beenden. Das ist nützlich für ein Skript, das zu festen Zeiten läuft.
- LeapMux bewahrt die Ereignisse von Agents und Terminals 7 Tage lang auf, höchstens 4.096 pro Tab. Wenn Ihr Skript länger pausiert, können ihm Ereignisse entgehen. Der Befehl meldet dann `stream.gap`.
- Ein Ereignis kann zweimal eintreffen, wenn das Skript stoppt, während der Befehl seine Position speichert. Die Felder `journal_id`, `tab_stream_id` und `sequence` sind dann in beiden Ausgaben gleich.

## Einen Befehl sicher wiederholen {#repeat-a-command-safely}

Wenn die Verbindung während eines Befehls abbricht, wissen Sie nicht, ob der Agent Ihre Nachricht erhalten hat. Mit `--request-id` können Sie denselben Befehl erneut ausführen. LeapMux gibt dann das Ergebnis der ersten Ausführung zurück und sendet nichts doppelt:

```sh
leapmux agent send "$A" "Write the release notes" --wait --timeout 10m \
  --request-id "release-notes-1.4"
```

Das funktioniert bei `agent send`, `agent open`, `agent fork` und `terminal run`. Es gelten drei Regeln:

- Verwenden Sie für jede neue Nachricht eine neue ID. Ein Befehl mit derselben ID und einem anderen Text schlägt mit `conflict` fehl.
- Wiederholen Sie den Befehl, wenn er mit dem Exit-Code 7 fehlgeschlagen ist. Der Hub oder der Rechner war nicht verfügbar, und ein neuer Versuch kann erfolgreich sein.
- Für eine Nachricht, die Sie mit `--at` planen, geben Sie einen absoluten Zeitpunkt an, zum Beispiel `2026-12-24T09:00:00Z`. Ein relativer Zeitpunkt wie `+10m` ist bei jeder Ausführung ein anderer.

Ohne `--request-id` wählt LeapMux eine ID und gibt sie in der Fehlermeldung aus. `leapmux agent request-status <agent> <request-id>` zeigt, was mit einer Nachricht geschehen ist.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### Ein Agent ist möglicherweise nicht gestartet {#an-agent-possibly-did-not-start}

Wenn die Verbindung abbricht, während `agent open` oder `agent fork` läuft, zeigt die Meldung einen Befehl, mit dem Sie den Start prüfen:

1. Führen Sie den Befehl `leapmux agent launch-status …` aus der Meldung aus.
2. Wenn er `ready` ausgibt, ist der Agent vorhanden. Wenn er `pending` ausgibt, startet der Agent noch. Wenn er `refused` ausgibt, ist der Agent nicht gestartet, und die Ausgabe nennt den Grund.
3. Wenn er `unknown` ausgibt, weiß der Rechner noch nichts von der Anfrage, aber die Anfrage kann noch eintreffen. Führen Sie den Wiederholungsbefehl aus der Meldung aus. Er verwendet dieselbe Anfrage-ID, damit kein zweiter Agent startet.

Die Meldung zeigt keinen Wiederholungsbefehl, wenn Sie `--file`, `--attach`, `--output-schema` oder die Standardeingabe verwendet haben. Prüfen Sie in diesem Fall den Status etwas später noch einmal.

### Das Warten endet sofort {#the-wait-ends-at-once}

- **`leapmux agent wait`:** Ein Agent erfüllt die Bedingung bereits. Zum Beispiel wartet er noch auf die Antwort auf eine Frage.
- **`--text` bei `leapmux terminal wait`:** Der Bildschirm zeigt den Text bereits. Um nur auf die Ausgabe eines neuen Befehls zu warten, starten Sie den Befehl mit [`leapmux terminal run --wait`](#wait-for-a-line-of-text).

## Verwandte Seiten {#related}

- [Befehle in einem Tab](/docs/cli/inside-a-tab/): Benachrichtigen Sie den Benutzer und zeigen Sie den Fortschritt an einem Tab an.
- [CLI-Referenz](/docs/reference/cli-reference/#exit-codes): alle Exit-Codes und was zu tun ist.
- [Agents aus der CI heraus starten](/docs/guides/run-in-ci/): ein vollständiger Job.
