---
title: "Agents aus der CI heraus starten"
description: "Bauen und testen Sie einen Commit per CI-Job auf Ihrem eigenen Rechner und lassen Sie einen Agent die Änderung prüfen. Bei einem Fehler schlägt der Job fehl."
type: docs
weight: 6
source_blob: fd07e8750d5a4294b3e9d4146c60e515be7cfb98
---

Mit dieser Anleitung erstellen Sie einen GitHub-Actions-Job, der einen Ihrer eigenen Rechner verwendet. Der Job baut und testet dort einen Commit, und danach prüft ein Agent die Änderung. Der Job schlägt fehl, wenn die Tests fehlschlagen oder wenn der Agent einen schwerwiegenden Fehler findet.

Dieselben Befehle können Sie in jedem anderen CI-System verwenden. Wenn ein Agent lediglich nach einem Zeitplan oder bei einem fehlgeschlagenen Prüfbefehl auf Ihrem eigenen Rechner laufen soll, verwenden Sie eine [Automatisierung](/docs/automations/) statt eines externen CI-Runners.

## Bevor Sie beginnen {#before-you-begin}

- Ein Hub, [den der CI-Runner über HTTPS erreichen kann](/docs/guides/host-a-hub/). Die Beispiele verwenden `https://hub.example.com`.
- Ein Administrator dieses Hubs, der in Schritt 1 ein Token erstellt.
- Einer Ihrer Rechner, der als [Worker](/docs/machines/workers/) mit diesem Hub verbunden ist. Der Worker ist das Programm, das die Agents dort ausführt. In den Beispielen heißt der Rechner `build-box`. Er hat:
  - Claude Code, installiert und angemeldet
  - Einen Klon des Repositorys in `/srv/app`, in dem `git fetch` ohne Passwort funktioniert
  - Einen Ordner `/srv/ci`, in den das Konto schreiben darf, unter dem LeapMux läuft
- Ein Workspace mit dem Titel `CI`, den Sie in der App mit dem Konto erstellen, dem `build-box` gehört.

{{< callout type="warning" >}}
Der Job führt Befehle mit Ihren Rechten auf Ihrem Rechner aus. Verwenden Sie ihn nur für Commits von Personen, denen Sie vertrauen, und niemals für Pull Requests aus Forks.
{{< /callout >}}

## 1. Ein Token erstellen {#1-create-a-token}

Ein Token gehört zu einem Konto und gewährt nur Zugriff auf die Worker und Workspaces dieses Kontos. Ein Administrator des Hubs erstellt es für das Konto, dem `build-box` gehört. In diesem Beispiel ist das `alice`.

Der Administrator führt diese Befehle auf einem Computer mit einem Webbrowser, dem Befehl `leapmux` und `jq` aus, in einem neuen Terminalfenster außerhalb von LeapMux:

```sh
export LEAPMUX_CONTROL_CONFIG_DIR="$(mktemp -d)"
leapmux auth login --hub https://hub.example.com \
  --scope "admin:users workspace:write agent:write worker:exec git:read"
leapmux admin api-token issue alice --hub https://hub.example.com \
  --installation-name "CI of app" --ttl 7776000 \
  --scope "workspace:write agent:write worker:exec git:read" --json |
  jq -r '.data.access_token // .error.message'
leapmux auth logout --hub https://hub.example.com
```

Der dritte Befehl kann den Browser noch einmal öffnen, um zu prüfen, wer Sie sind. Danach gibt er das Token einmalig aus oder den Grund, warum er fehlgeschlagen ist. Der letzte Befehl beendet die Anmeldung des Administrators, und das Token bleibt gültig.

- Die erste Zeile erstellt einen neuen, leeren Ordner für diese Anmeldung. Ohne sie ersetzt die Anmeldung Ihre normale Anmeldung.
- Die Anmeldung benötigt jede Berechtigung des Tokens, weil niemand mehr Rechte vergeben kann, als er selbst hat.
- Mit `--ttl 7776000` ist das Token 90 Tage gültig. Das Maximum ist {{< duration absolute-cap >}}. Das Token erneuert sich nicht selbst. Erstellen Sie daher ein neues, bevor es abläuft.

Speichern Sie das Token als Secret `LEAPMUX_TOKEN` des Repositorys auf GitHub.

## 2. Den Job hinzufügen {#2-add-the-job}

Speichern Sie diese Datei als `.github/workflows/check.yaml`. Ändern Sie die Werte unter `env`, den Build-Befehl und den Text für den Agent:

```yaml
name: Build and review
on:
  push:
    branches-ignore: [main]

jobs:
  check:
    runs-on: ubuntu-latest
    timeout-minutes: 60
    env:
      LEAPMUX_HUB: https://hub.example.com
      WORKER: name:build-box
      REPO: /srv/app
      CHECKOUT: /srv/ci/${{ github.run_id }}-${{ github.run_attempt }}
    steps:
      - name: Install LeapMux and sign in
        env:
          LEAPMUX_TOKEN: ${{ secrets.LEAPMUX_TOKEN }}
        run: |
          curl -fsSL https://leapmux.dev/install.sh | sh
          export LEAPMUX_CONTROL_CONFIG_DIR="$RUNNER_TEMP/leapmux"
          printf '%s' "$LEAPMUX_TOKEN" |
            "$HOME/.local/bin/leapmux" auth login --hub "$LEAPMUX_HUB" --with-token
          echo "LEAPMUX_CONTROL_CONFIG_DIR=$LEAPMUX_CONTROL_CONFIG_DIR" >> "$GITHUB_ENV"
          echo "$HOME/.local/bin" >> "$GITHUB_PATH"

      - name: Check out the commit on the Worker
        run: |
          leapmux worker exec "$WORKER" --dir "$REPO" -- git fetch origin main "$GITHUB_SHA"
          leapmux worker exec "$WORKER" --dir "$REPO" -- git worktree add --detach "$CHECKOUT" "$GITHUB_SHA"

      - name: Build and test
        run: |
          leapmux worker exec "$WORKER" --dir "$CHECKOUT" --timeout 30m -- \
            bash -lc 'npm ci && npm test'

      - name: Review the change
        run: |
          AGENT=$(leapmux agent open --provider claude --permissions smart -q \
            --worker "$WORKER" --workspace title:CI --dir "$CHECKOUT" \
            --title "Review $GITHUB_RUN_ID" \
            --request-id "open-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT")
          echo "AGENT=$AGENT" >> "$GITHUB_ENV"
          cat > schema.json <<'JSON'
          {
            "type": "object",
            "required": ["blocking", "summary"],
            "properties": {
              "blocking": { "type": "boolean" },
              "summary": { "type": "string" }
            }
          }
          JSON
          leapmux agent send "$AGENT" --wait --timeout 15m --output-schema schema.json \
            --request-id "review-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" \
            "Review the change from origin/main to HEAD. Do not change files. Set blocking to true only for a bug that must be fixed before the merge." \
            > review.json
          cat review.json
          jq -e '.blocking | not' review.json

      - name: Clean up
        if: always()
        run: |
          [ -z "$AGENT" ] || leapmux agent close "$AGENT" --worktree keep --allow-busy || true
          leapmux worker exec "$WORKER" --dir "$REPO" -- git worktree remove --force "$CHECKOUT"
```

Pushen Sie einen Branch. Der Job gibt die Ausgabe der Tests und das Ergebnis der Prüfung als JSON aus. Solange der Agent arbeitet, sehen Sie ihn auch als Tab im Workspace `CI`.

## So funktioniert der Job {#how-the-job-works}

- **`worker exec` gibt den Exit-Code des Programms zurück.** Ein fehlgeschlagener Test lässt daher den Schritt fehlschlagen.
- **Der Commit erhält einen eigenen Ordner auf dem Worker.** Zwei Jobs können gleichzeitig laufen, und Ihr Klon in `/srv/app` bleibt unverändert.
- **Die Antwort wird geprüft.** Mit `--output-schema` ist die Antwort immer JSON, das dem Schema entspricht. Andernfalls schlägt der Befehl fehl. `jq -e` lässt den Schritt fehlschlagen, wenn `blocking` den Wert `true` hat.
- **Niemand beantwortet Rückfragen.** Wenn der Agent um eine Genehmigung bittet, stoppt `agent send` mit dem Exit-Code 6. Mit `--permissions smart` fragt der Agent seltener. Siehe [Berechtigungen und Genehmigungen](/docs/agents/permissions/).
- **Das Token bleibt gültig.** Der Job führt `leapmux auth logout` nicht aus, weil dieser Befehl das Token auch für alle späteren Jobs ungültig macht.

Jede Person, die das Token hat, kann auf allen Workern des zugehörigen Kontos Programme ausführen. Geben Sie jedem Repository ein eigenes Token, damit Sie jedes einzeln widerrufen können. Um ein Token zu widerrufen, melden Sie sich in einem Browser mit dem zugehörigen Konto (`alice`) bei LeapMux an, öffnen Sie **Preferences → Apps** und klicken Sie neben dem Namen des Tokens, `CI of app`, auf **Revoke**. Auch ein neues Passwort für dieses Konto macht alle seine Tokens ungültig.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

| Exit-Code | Ursache | Was zu tun ist |
| --- | --- | --- |
| 3 | Das Token ist abgelaufen oder widerrufen, oder ihm fehlt eine Berechtigung. | Erstellen Sie ein neues Token. |
| 4 | Das Konto des Tokens hat keinen Worker `build-box` oder keinen Workspace `CI`. | Prüfen Sie die Namen und das Konto. |
| 6 | Der Agent hat etwas gefragt, die Zeit ist abgelaufen, oder keine Antwort entsprach dem Schema. | Öffnen Sie den Tab im Workspace `CI`, während der Job läuft, oder geben Sie dem Agent eine klarere Aufgabe. |
| 7 | Der Worker ist offline. | Starten Sie ihn und führen Sie den Job noch einmal aus. |

- **Der Fehler lautet `version_mismatch`:** Der Job installiert die neueste Version von LeapMux, und auf Ihrem Hub oder auf `build-box` läuft eine ältere. [Aktualisieren Sie beide](/docs/self-hosting/upgrade-backup-remove/). Wenn der Job bei der Version Ihres Hubs bleiben soll, setzen Sie [`LEAPMUX_VERSION`](/docs/getting-started/installation/#install-the-leapmux-command) für das Installationsskript. Eine Vorabversion wird entfernt, sobald es drei neuere gibt. Diese Lösung hilft daher auf Dauer nur mit einer stabilen Version.
- **Der Worker findet `npm` nicht:** `bash -lc` liest das Profil des Kontos. Fügen Sie das Programm dort zum `PATH` hinzu.
- **`git fetch` schlägt fehl:** Das Konto auf dem Worker benötigt einen eigenen Zugriff auf das Repository, zum Beispiel einen Deploy-Key.

## Nächste Schritte {#next-steps}

- [Auf Agents, Terminals und Ereignisse warten](/docs/cli/waits-and-events/): weitere Möglichkeiten, auf einen Agent zu warten.
- [Befehle auf einem anderen Rechner ausführen](/docs/cli/remote-commands/): Kopieren Sie Dateien und unterscheiden Sie ein fehlgeschlagenes Programm von einer fehlgeschlagenen Verbindung.
- [CLI-Referenz](/docs/reference/cli-reference/#exit-codes): alle Exit-Codes.
