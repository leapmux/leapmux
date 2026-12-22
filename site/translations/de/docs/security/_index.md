---
title: "Sicherheit"
description: "Was ein LeapMux-Server sehen kann und was nicht, wie Anmeldung und Token funktionieren, wo jedes Secret liegt und was nach einem Gerätediebstahl zu tun ist."
type: docs
weight: 9
sidebar:
  open: false
source_blob: ed67fe9459ae6bd96d5fc2e94e1d8c5e4dab44f4
---

Diese Seiten richten sich an Personen, die einen Hub betreiben, und an Personen, die einen Hub prüfen. Wenn Sie LeapMux nur auf einem einzigen Computer verwenden, genügt es, den Abschnitt [Solo-Modus](/docs/security/trust-model/#solo-mode) zu lesen.

{{< cards >}}
  {{< card link="/docs/security/trust-model/" title="Vertrauensmodell" icon="shield-check" subtitle="Was der Hub sehen kann und was nicht, und wovor die Verschlüsselung Sie nicht schützt." >}}
  {{< card link="/docs/security/authentication/" title="Anmeldung und erhöhte Berechtigung" icon="key" subtitle="Wer sich anmelden kann, warum LeapMux erneut nachfragt und wie lange ein Zugriff gilt." >}}
  {{< card link="/docs/security/end-access/" title="Zugriff beenden" icon="shield-exclamation" subtitle="Was nach einem Diebstahl zu tun ist und wie Sie eine einzelne Art von Zugriff beenden." >}}
  {{< card link="/docs/security/encryption-and-data/" title="Verschlüsselung und Daten" icon="database" subtitle="Jede Datei und jede Tabelle mit Daten, wie sie geschützt ist und wie Sie die Schlüssel rotieren." >}}
  {{< card link="/docs/security/cryptography/" title="Kryptografie" icon="lock-closed" subtitle="Der Handshake, die Algorithmen, die Grenzwerte und die Schlüsselformate des verschlüsselten Kanals." >}}
{{< /cards >}}

Um eine Sicherheitslücke zu melden, folgen Sie der [Sicherheitsrichtlinie](https://github.com/leapmux/leapmux/blob/main/SECURITY.md). Erstellen Sie kein öffentliches Issue.
