---
title: "Selbst hosten"
description: "Betreiben Sie einen LeapMux-Hub für Ihr Team oder Ihre Rechner: einrichten, über HTTPS bereitstellen, Konten und Worker verwalten, sichern und aktualisieren."
type: docs
weight: 8
sidebar:
  open: false
source_blob: 3fcbb30ac09e3cadf91c7a047167f437c51d579a
---

Dieser Abschnitt richtet sich an die Person, die einen Hub betreibt, also den Server, mit dem sich ein Team oder Ihre eigenen Rechner verbinden. Wenn Sie LeapMux auf einem einzelnen Computer verwenden, mit LeapMux Desktop oder `leapmux up`, benötigen Sie diesen Abschnitt nicht.

Beginnen Sie mit der Anleitung [Einen Hub auf Ihrem Server betreiben](/docs/guides/host-a-hub/). Sie führt von einem leeren Server zu einem Hub mit HTTPS und zwei Workern. Gehen Sie danach die [Checkliste für den Produktivbetrieb](/docs/self-hosting/production-checklist/) durch, bevor sich andere Personen anmelden.

## Den Hub einrichten und betreiben {#set-up-and-run-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/production-checklist/" title="Checkliste für den Produktivbetrieb" icon="check-circle" subtitle="Was erfüllt sein muss, bevor Ihr Team den Hub verwendet." >}}
  {{< card link="/docs/self-hosting/run-modes/" title="Ausführungsmodi" icon="server" subtitle="Was hub, worker, solo und dev ausführen und wer sich anmelden muss." >}}
  {{< card link="/docs/self-hosting/services/" title="Als Dienst ausführen" icon="play" subtitle="Start bei der Anmeldung oder beim Hochfahren, Status, Logs und gespeicherte Einstellungen." >}}
  {{< card link="/docs/self-hosting/containers/" title="In einem Container ausführen" icon="cube" subtitle="Docker und Compose, ein eigenes Image mit einem Agent und der Benutzer." >}}
  {{< card link="/docs/self-hosting/upgrade-backup-remove/" title="Aktualisieren, sichern und entfernen" icon="refresh" subtitle="Daten sichern, eine neue Version installieren und zur alten zurückkehren." >}}
{{< /cards >}}

## Den Hub konfigurieren {#configure-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/configuration/" title="Konfiguration" icon="cog" subtitle="Wo Sie eine Option festlegen, welcher Wert gilt und welche Datenbank die richtige ist." >}}
  {{< card link="/docs/self-hosting/configuration-reference/" title="Konfigurationsreferenz" icon="document-text" subtitle="Alle Optionen, Einstellungen, Health-Endpunkte und Metriken." >}}
  {{< card link="/docs/self-hosting/reverse-proxy/" title="Reverse-Proxy" icon="globe-alt" subtitle="HTTPS mit Caddy, nginx, Traefik, HAProxy oder Apache." >}}
{{< /cards >}}

## Personen und Rechner verwalten {#manage-people-and-machines}

{{< cards >}}
  {{< card link="/docs/self-hosting/managing-workers/" title="Worker verwalten" icon="chip" subtitle="Rechner per Skript registrieren, mit einem anderen Hub verbinden oder entfernen." >}}
  {{< card link="/docs/self-hosting/worker-browser/" title="Browser auf einem Worker" icon="desktop-computer" subtitle="Einen Rechner für Browser-Tabs vorbereiten." >}}
  {{< card link="/docs/self-hosting/sign-in-providers/" title="Anmeldeanbieter" icon="key" subtitle="Die Anmeldung mit GitHub, Google, Apple oder Ihrem Unternehmenskonto." >}}
  {{< card link="/docs/self-hosting/app-authorization/" title="App-Autorisierung" icon="shield-check" subtitle="Festlegen, welche Apps Ihre Benutzer um Zugriff bitten dürfen." >}}
  {{< card link="/docs/self-hosting/admin-cli/" title="Einen laufenden Hub verwalten" icon="terminal" subtitle="Konten erstellen, Sitzungen beenden und Token ausstellen." >}}
  {{< card link="/docs/self-hosting/recover/" title="Zugriff wiederherstellen" icon="support" subtitle="Den ersten Administrator erstellen oder helfen, wenn sich niemand anmelden kann." >}}
{{< /cards >}}

Lesen Sie auch die Seite [Vertrauensmodell](/docs/security/trust-model/), bevor Sie den Hub für andere Personen öffnen. Sie beschreibt, was der Hub sehen kann.

## Wo Sie was ändern {#where-to-change-what}

LeapMux lässt sich auf drei Wegen verwalten. Die App und `leapmux admin` benötigen einen laufenden Hub und einen Administrator, der sich anmelden kann. `leapmux recover` benötigt beides nicht. Dieser Befehl arbeitet auf dem Server direkt mit den Dateien des Hubs.

| Aufgabe | In der App | `leapmux admin` | `leapmux recover` |
| --- | --- | --- | --- |
| Die Einstellungen des Hubs ändern, zum Beispiel Registrierung, E-Mail und Limits | **Preferences → Administration** | `settings`, `captcha`, `rate-limit` | Nein |
| Die Listen-Adressen ansehen | Nur im Modus `solo`: **Network Access** | `network status` | Nein |
| Anmeldeanbieter einrichten | Nein | `idp` | Nein |
| Apps für alle Benutzer verwalten | **Hub-Wide Apps** | `app` | Nein |
| Konten erstellen, ändern und löschen | Nein | `user` | `create-admin` für den ersten Administrator und `reset-password` |
| Sitzungen anderer Personen beenden und deren Token widerrufen | Nein | `session`, `api-token`, `delegation-token` | Nein |
| Worker und Registrierungsschlüssel verwalten | Ihre eigenen, im Abschnitt **Workers** | `worker` für alle Benutzer | Nein |
| Die Verschlüsselungsschlüssel ändern | Nein | Nein | `encryption-key` |
| Das Datenbankschema prüfen oder aktualisieren | Nein | Nein | `db` |

In den Modi `hub` und `dev` ändern Sie die Listen-Adressen in der [Konfigurationsdatei](/docs/self-hosting/configuration/).
