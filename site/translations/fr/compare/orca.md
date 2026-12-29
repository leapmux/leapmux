---
title: "LeapMux et Orca"
description: "Comparaison de LeapMux et d’Orca, l’application de bureau open source pour exécuter des agents en parallèle : machines distantes, relais et critères de choix."
weight: 2
source_blob: d7e9bab88d689f649e172200c66b512462d342c6
---

Orca est une application de bureau open source qui exécute plusieurs agents de programmation côte à côte, chacun dans son propre worktree Git. LeapMux remplit le même rôle. La différence principale est le relais : avec LeapMux, vous l’hébergez vous-même, et il relie les machines situées derrière un NAT à l’application de bureau et à n’importe quel navigateur.

Les informations sur Orca figurant sur cette page proviennent de son site, de sa documentation et de son dépôt, consultés le {{< compare-checked >}}.

## La différence principale {#the-main-difference}

Orca réunit une plus grande partie du travail de développement dans une seule application. Il comprend un éditeur de code, des notes sur les lignes d’un diff, les pull requests, les issues, des plugins et des bots qui reçoivent des tâches depuis des applications de messagerie. Il propose des applications pour téléphone, ainsi qu’un client web que vous associez à votre propre serveur Orca.

LeapMux reste plus proche des agents et des machines. Sur un seul ordinateur, il n’a besoin d’aucun serveur distinct. Pour les machines situées derrière un NAT, vous hébergez un serveur relais, vers lequel chaque machine établit une connexion sortante. Le trafic entre votre écran et la machine est chiffré de bout en bout, avec un handshake hybride post-quantique. La page [Modèle de confiance](/docs/security/trust-model/) indique ce que le relais peut ou ne peut pas voir.

Les deux outils exécutent des agents sur votre ordinateur, configurent une machine distante via SSH et affichent des onglets de navigateur que les agents peuvent contrôler.

## Correspondance des concepts {#how-the-concepts-map}

{{< compare-table tool="orca" >}}

## Quand choisir Orca {#choose-orca-when}

- Vous souhaitez davantage d’agents. Orca configure 42 agents et propose une discussion structurée pour 20 d’entre eux. LeapMux prend en charge {{< agent-provider-count >}} agents.
- Vous souhaitez des applications iOS et Android, avec des notifications push et la dictée vocale. Celles d’Orca sont en version bêta. LeapMux n’a pas d’application pour téléphone, mais fonctionne dans le navigateur d’un téléphone.
- Vous souhaitez des bots qui reçoivent des tâches depuis Slack, Discord, Telegram, GitHub ou Linear, ou depuis un webhook. LeapMux propose des [automatisations](/docs/automations/) planifiées ou déclenchées par une vérification, mais aucune intégration de messagerie ni aucun webhook.
- Vous souhaitez un éditeur, des notes sur les lignes d’un diff, les pull requests ou des plugins dans la même application.
- Vous souhaitez qu’un nouveau worktree exécute un script de préparation, ou reçoive des fichiers ignorés comme `.env`. LeapMux crée le worktree uniquement à partir de Git.
- Vous avez besoin d’une licence open source. Orca est sous licence MIT, tandis que LeapMux est un logiciel à [code source disponible (source-available)](/docs/reference/legal/).
- Vous souhaitez un produit publié en version stable et soutenu par une large communauté. LeapMux est un logiciel en préversion.

## Quand choisir LeapMux {#choose-leapmux-when}

- Vos agents s’exécutent sur une machine située derrière un NAT, et vous souhaitez y accéder depuis n’importe quel navigateur sans VPN. Orca dispose aussi d’un client web, mais celui-ci a besoin d’un accès réseau au serveur Orca, par exemple via Tailscale.
- Vous souhaitez héberger vous-même le relais. Orca dispose aussi d’un relais chiffré de bout en bout. Ce relais est exploité par Orca, nécessite un compte Orca et n’est utilisé que par l’application pour téléphone.
- Vos agents s’exécutent sur des hôtes SSH, et vous souhaitez y retrouver la même discussion que sur votre propre ordinateur. Dans Orca, une discussion sur un hôte SSH est une vue du terminal de l’agent, et non sa discussion structurée.
- Vous souhaitez que les approbations soient activées pour un nouvel agent. Orca démarre la plupart des agents sans demandes d’approbation, et un paramètre permet de modifier ce comportement. LeapMux ne désactive jamais les approbations de lui-même, mais [quelques agents](/docs/agents/permissions/#what-a-new-agent-can-do), comme Pi, ne demandent jamais votre accord.
- Vous souhaitez que plusieurs personnes utilisent un même serveur, chacune avec ses propres identifiants et ses espaces de travail privés.
- Vous ne souhaitez aucun rapport d’utilisation. Orca envoie des événements d’utilisation du produit, sauf si vous désactivez cette fonction, tandis que LeapMux n’en envoie aucun.
- Vous souhaitez savoir, avant de commencer, ce qui fonctionne avec chaque agent. Chaque cellule de la [Matrice des fonctionnalités des agents](/docs/reference/agent-feature-matrix/) s’appuie sur un test de bout en bout réussi.

## Migrer depuis Orca {#move-from-orca}

LeapMux ouvre les worktrees d’Orca tels quels, car ce sont des worktrees Git ordinaires. La page [Migrer depuis tmux ou un autre outil](/docs/getting-started/migrating/) décrit la procédure.
