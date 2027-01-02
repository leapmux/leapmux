---
title: "Eine App für LeapMux entwickeln"
description: "App registrieren, mit Erlaubnis einer Person ein Token abrufen, einen LeapMux-Hub mit curl aufrufen und erfahren, was über HTTPS möglich ist und was nicht."
type: docs
weight: 8
source_blob: a616653965c2113bfdae0564d8ca0728180a3639
---

Diese Anleitung führt Sie vom ersten Schritt bis zu einem funktionierenden Aufruf: Am Ende listet Ihre App die Workspaces einer Person auf. Sie verwenden dabei nur `curl` und `openssl` und sehen daher jede Anfrage.

Für ein eigenes Skript benötigen Sie keine App. Verwenden Sie dafür den [Befehl `leapmux`](/docs/cli/cli-guide/). Eine App benötigen Sie, wenn andere Personen Ihrem Programm erlauben, ihr LeapMux-Konto zu verwenden.

LeapMux hat noch keine stabile Version. Eine neue Version kann die Aufrufe auf dieser Seite ändern.

## Bevor Sie beginnen {#before-you-start}

- Ein Hub, den Sie in einem Browser öffnen können. Das kann Ihr eigener Computer sein: Führen Sie `leapmux up` aus und verwenden Sie `http://localhost:4327` als Adresse. LeapMux Desktop hat im Solo-Modus standardmäßig keine solche Adresse.
- Ein Konto auf diesem Hub.
- Eine Shell mit `curl` und `openssl`.

## 1. Die App registrieren {#1-register-the-app}

1. Öffnen Sie in LeapMux **Preferences → Apps** und klicken Sie auf **Register an App**.
2. Geben Sie einen Namen ein, zum Beispiel `My first app`.
3. Geben Sie in das Feld für Weiterleitungsadressen `http://127.0.0.1/callback` ein. Lassen Sie den Port weg: Für `127.0.0.1` und `localhost` akzeptiert LeapMux jeden Port, sodass Ihre App bei jedem Start einen freien Port verwenden kann. Bei jedem anderen Host muss die Adresse exakt übereinstimmen, einschließlich des Ports.
4. Behalten Sie den Typ **Public** bei und wählen Sie die Berechtigungen `workspace:read` und `worker:read` aus.
5. Klicken Sie auf **Register** und bestätigen Sie Ihre Identität, wenn LeapMux danach fragt.

Die App erscheint in der Liste. Unter ihrem Namen sehen Sie die Client-ID, eine lange Folge von Buchstaben und Ziffern. Kopieren Sie diese ID.

## 2. Um Erlaubnis bitten {#2-ask-for-permission}

Ersetzen Sie die ersten beiden Werte und führen Sie dies in Ihrer Shell aus:

```bash
HUB=https://hub.example.com
CLIENT_ID=<your-client-id>

REDIRECT=http://127.0.0.1:8976/callback
VERIFIER=$(openssl rand -hex 32)
CHALLENGE=$(printf '%s' "$VERIFIER" | openssl dgst -sha256 -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')
STATE=$(openssl rand -hex 16)

echo "$HUB/oauth/authorize?response_type=code&client_id=$CLIENT_ID&redirect_uri=$REDIRECT&state=$STATE&code_challenge=$CHALLENGE&code_challenge_method=S256"
```

1. Öffnen Sie die ausgegebene Adresse in Ihrem Browser. LeapMux kann Sie zuerst auffordern, sich anzumelden oder Ihre Identität zu bestätigen. Danach zeigt es den Namen Ihrer App und markiert die beiden Berechtigungen.
2. Klicken Sie auf **Allow**.
3. Der Browser zeigt jetzt einen Fehler, weil auf Port 8976 nichts lauscht. Das ist richtig so. Eine echte App würde dort lauschen. Sehen Sie sich das Adressfeld an:

   ```text
   http://127.0.0.1:8976/callback?code=2gNL67mf...&state=9f1c...
   ```

4. Kopieren Sie den Text zwischen `code=` und `&state`. Für den nächsten Schritt haben Sie {{< duration authorization-code-ttl >}} Zeit.

Eine echte App prüft außerdem, ob `state` mit dem Wert übereinstimmt, den sie gesendet hat.

## 3. Ein Token abrufen {#3-get-a-token}

```bash
CODE=<the-code-that-you-copied>

curl -sS "$HUB/oauth/token" \
  -d grant_type=authorization_code \
  -d client_id="$CLIENT_ID" \
  -d code="$CODE" \
  -d code_verifier="$VERIFIER" \
  -d redirect_uri="$REDIRECT"
```

Die Antwort ist JSON. Kopieren Sie den Wert von `access_token`. Er beginnt mit `lmx_a` und gilt {{< duration access-token >}}. Mit `refresh_token` erhalten Sie ein neues Token, wie der Abschnitt [Ein Token erneuern](/docs/reference/oauth-api/#refresh-a-token) beschreibt.

## 4. Einen Aufruf ausführen {#4-make-a-call}

```bash
TOKEN=<your-access-token>

curl -sS "$HUB/leapmux.v1.WorkspaceService/ListWorkspaces" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{}'
```

Sie sehen Ihre nicht archivierten Workspaces:

```json
{"workspaces":[{"id":"6Je27Zdn...","createdBy":"UB6oYRKf...","archiveState":"WORKSPACE_ARCHIVE_STATE_ACTIVE","createdAt":"2026-12-22T09:03:14.744Z"}]}
```

Die Antwort enthält keine Titel, weil [nur die Worker die Titel speichern](/docs/security/trust-model/#how-leapmux-protects-workspace-titles). Ein Worker gibt die Titel über den verschlüsselten Kanal zurück, mit der Methode `ListWorkspaceInfo`. Der Befehl `leapmux workspace list` erledigt dies für Sie, wenn einer Ihrer Worker online ist.

Jeder Aufruf hat diese Form ([Connect-Protokoll](https://connectrpc.com/docs/protocol/)):

- **Methode:** immer `POST`.
- **Pfad:** `/leapmux.v1.<Service>/<Method>`. Die Dateien in [`proto/leapmux/v1`](https://github.com/leapmux/leapmux/tree/main/proto/leapmux/v1) führen alle Dienste, Methoden und Felder auf.
- **Body:** ein JSON-Objekt mit den Feldern der Anfrage. Senden Sie `{}`, wenn Sie keine benötigen. Ein leerer Body ist ein Fehler.
- **Antwort:** ein JSON-Objekt mit Namen wie `createdAt`. Leere Felder werden weggelassen, daher ergibt ein Konto ohne Workspaces `{}`. 64-Bit-Zahlen werden als Zeichenkette übertragen.

Mit einer Connect-Bibliothek für Ihre Sprache können Sie aus diesen Dateien auch einen typisierten Client generieren.

## Was über HTTPS möglich ist {#what-works-over-https}

Der Hub beantwortet nur die Aufrufe, die er selbst verarbeiten kann. Agents, Terminals und Dateien befinden sich auf einem Worker, und ein Programm erreicht sie nur über den Ende-zu-Ende-verschlüsselten Kanal.

| Berechtigung | Über HTTPS | Über den verschlüsselten Kanal |
| --- | --- | --- |
| `account:read`, `account:write` | Das Profil und die Einstellungen des Kontos | Nichts |
| `workspace:read`, `workspace:write` | Workspaces, das Layout und welche Tabs existieren | Die Titel der Workspaces, Benachrichtigungen und der Statustext eines Tabs |
| `worker:read` | Die Liste der Worker und welche davon online sind | Der Name und das System eines Workers und der Kanal selbst |
| `worker:admin` | Registrierungsschlüssel und das Entfernen eines Workers | Ein neuer Name, ein Neustart und Rechner über SSH |
| `memory:read`, `memory:write` | Nichts | Das [gemeinsame Gedächtnis](/docs/workspace/shared-memory/) und die Rollen |
| `automation:read`, `automation:write` | Nichts | [Automatisierungen](/docs/automations/), deren Ereignisse und deren Ausführungen |
| `agent:*`, `artifact:*`, `browser:*`, `file:*`, `terminal:*` | Einen Tab dieses Typs schließen, zusammen mit `workspace:write` und `worker:read` | Alles andere |
| `computer:*` | Nichts | Alles |
| `git:*`, `tunnel:open`, `worker:exec`, `worker:setup` | Nichts | Alles |
| `admin:*` | Alles, außer [sechs Aktionen](/docs/security/authentication/#elevation-on-the-command-line), zum Beispiel dem Erstellen eines Kontos. Der Benutzer muss Administrator sein, und die meisten Aufrufe erfordern ein [Step-up](/docs/reference/oauth-api/#step-up) (zusätzliche Bestätigung der Identität). | |

LeapMux hat keine Client-Bibliothek für den verschlüsselten Kanal. Lassen Sie Ihre App für diese Aufrufe den [Befehl `leapmux`](/docs/cli/cli-guide/) mit dem Token der Person starten. Führen Sie dieses Beispiel in einer Shell außerhalb von LeapMux aus. Die erste Zeile gibt der App einen Ordner für ihre eigenen Einstellungen und ihre eigene Anmeldung:

```bash
export LEAPMUX_CONTROL_CONFIG_DIR="$PWD/leapmux-app"
printf '%s' "$TOKEN" | leapmux auth login --hub "$HUB" --with-token
leapmux worker list
```

Sie sehen die Worker der Person. Deren Namen kommen über den verschlüsselten Kanal, und `worker:read` erlaubt das. Ein Befehl wie `leapmux agent list` benötigt zusätzlich `agent:read`. Die Anmeldung läuft zusammen mit dem Zugriffstoken ab. Wiederholen Sie die Anmeldung daher nach jeder Erneuerung.

[`leapmux rpc`](/docs/reference/commands/auth-and-session/) ruft eine einzelne Methode eines Workers direkt auf.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

| Antwort | Grund |
| --- | --- |
| `401` mit `unauthenticated` | Das Token ist falsch oder abgelaufen. Erneuern Sie es. |
| `403` mit `this app was not granted the ... permission` | Der Benutzer hat diese Berechtigung nicht erlaubt, oder sie fehlt in der Registrierung. Beginnen Sie mit den richtigen Berechtigungen noch einmal bei Schritt 2. |
| `403` mit `this app's authorization does not cover ...` | [Das ist keiner App möglich.](/docs/security/authentication/#what-an-app-can-never-do) |
| `200` mit einer HTML-Seite | Der Hub hat diese Methode nicht. Prüfen Sie die Schreibweise. Verwenden Sie für eine Methode eines Workers den verschlüsselten Kanal. |
| `invalid_grant` in Schritt 3 | Der Code ist älter als {{< duration authorization-code-ttl >}}, wurde bereits verwendet oder gehört zu einem anderen `VERIFIER`. Beginnen Sie noch einmal bei Schritt 2. |

## Nächste Schritte {#next-steps}

- Die Seite [OAuth-API](/docs/reference/oauth-api/) enthält alle Anfragen und den Ablauf für einen Computer ohne Browser.
- Die Seite [App-Autorisierung](/docs/self-hosting/app-authorization/) erklärt jede Berechtigung und beschreibt, wie ein Administrator Ihre App für alle verfügbar macht.
- Die Seite [Auf Agents, Terminals und Ereignisse warten](/docs/cli/waits-and-events/) zeigt, wie Sie mit dem Befehl `leapmux` auf einen Agent warten.
