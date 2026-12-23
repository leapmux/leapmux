---
title: "Sécurité"
description: "Ce qu’un serveur LeapMux peut voir ou non, l’authentification et les jetons, l’emplacement de chaque secret et la marche à suivre en cas de vol d’un appareil."
type: docs
weight: 9
sidebar:
  open: false
source_blob: ed67fe9459ae6bd96d5fc2e94e1d8c5e4dab44f4
---

Ces pages s’adressent aux personnes qui exploitent un Hub et à celles qui en évaluent la sécurité. Si vous utilisez LeapMux sur un seul ordinateur, il vous suffit de lire la section [Mode Solo](/docs/security/trust-model/#solo-mode).

{{< cards >}}
  {{< card link="/docs/security/trust-model/" title="Modèle de confiance" icon="shield-check" subtitle="Ce que le Hub peut voir ou non, et ce contre quoi le chiffrement ne vous protège pas." >}}
  {{< card link="/docs/security/authentication/" title="Authentification et élévation de privilèges" icon="key" subtitle="Qui peut se connecter, pourquoi LeapMux vous demande de confirmer votre identité et combien de temps dure un accès." >}}
  {{< card link="/docs/security/end-access/" title="Mettre fin à un accès" icon="shield-exclamation" subtitle="Que faire après un vol, et comment mettre fin à un type d’accès précis." >}}
  {{< card link="/docs/security/encryption-and-data/" title="Chiffrement et données" icon="database" subtitle="Chaque fichier et chaque table qui contient des données, leur protection et le renouvellement des clés." >}}
  {{< card link="/docs/security/cryptography/" title="Cryptographie" icon="lock-closed" subtitle="Le handshake, les algorithmes, les limites et les formats de clés du canal chiffré." >}}
{{< /cards >}}

Pour signaler une vulnérabilité, suivez la [politique de sécurité](https://github.com/leapmux/leapmux/blob/main/SECURITY.md). N’ouvrez pas d’issue publique.
