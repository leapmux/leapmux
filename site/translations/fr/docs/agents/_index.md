---
title: "Agents"
description: "Travaillez avec des agents de programmation dans LeapMux : démarrage, discussion, file d’attente, demandes d’approbation, redémarrage, fork et coûts."
type: docs
weight: 3
sidebar:
  open: false
source_blob: 38c0fcf488f4e4eb8fbda05614fd6d0da57c37a8
---

Un onglet d’agent exécute le véritable programme en ligne de commande d’un agent de programmation, comme Claude Code ou Codex. LeapMux affiche sa conversation, ses appels d’outils et ses questions. L’agent utilise l’installation et l’authentification dont il dispose déjà sur votre machine.

LeapMux prend en charge {{< agent-provider-count >}} agents. Les [pages des agents](/agents/) expliquent comment configurer chacun d’eux et ce qui fonctionne avec lui.

{{< cards >}}
  {{< card link="/docs/agents/start-an-agent/" title="Démarrer un agent" icon="play" subtitle="Choisissez le dossier, l’agent et le modèle, puis envoyez le premier message." >}}
  {{< card link="/docs/agents/chat/" title="Discuter avec un agent" icon="chat" subtitle="Envoyez des fichiers, arrêtez l’agent, lisez son travail et changez son modèle." >}}
  {{< card link="/docs/agents/side-chats/" title="Poser une question dans une discussion parallèle" icon="question-mark-circle" subtitle="Posez une question sur du code ou une réponse sans modifier la conversation." >}}
  {{< card link="/docs/agents/input-queue/" title="File d’attente, envois planifiés et réorientation" icon="clock" subtitle="Envoyez des messages pendant que l’agent travaille, maintenant ou plus tard." >}}
  {{< card link="/docs/agents/permissions/" title="Autorisations et approbations" icon="shield-check" subtitle="Découvrez pourquoi un agent vous demande votre accord, et réglez la fréquence de ses demandes." >}}
  {{< card link="/docs/agents/restart-and-fork/" title="Redémarrage, reprise et fork" icon="refresh" subtitle="Chargez une nouvelle version, reprenez une ancienne session ou explorez une autre piste." >}}
  {{< card link="/docs/agents/transcript-navigation/" title="Se repérer dans une longue discussion" icon="view-list" subtitle="Accédez directement à un prompt, à une erreur ou au premier nouveau message." >}}
  {{< card link="/docs/agents/usage/" title="Utilisation et limites" icon="chart-bar" subtitle="Consultez vos tokens, vos coûts et les limites de vos forfaits." >}}
  {{< card link="/docs/agents/hermes-gateway/" title="Redémarrer la passerelle Hermes" icon="server" subtitle="Redémarrez le service qui exécute vos onglets Hermes." >}}
{{< /cards >}}
