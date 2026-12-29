---
title: "LeapMux et Paseo"
description: "Comparaison de LeapMux et de Paseo, l’environnement open source pour agents de programmation : comptes, relais, SSH, agents et critères de choix."
weight: 6
source_blob: e79b0caf241fb407aa574742f53db92066fa140a
---

Paseo est un environnement de développement open source pour les agents de programmation. Un daemon s’exécute sur la machine qui contient votre code. Une application de bureau, une application web, des applications pour téléphone et un outil en ligne de commande s’y connectent. Parmi les outils présentés dans ces pages, Paseo est le plus proche de LeapMux : tous deux exécutent les agents sur des machines que vous choisissez, et tous deux disposent d’un relais qui achemine un trafic chiffré de bout en bout.

Les informations sur Paseo figurant sur cette page proviennent de son site, de sa documentation et de ses dépôts, consultés le {{< compare-checked >}}.

## La différence principale {#the-main-difference}

Paseo relie vos appareils à un ou plusieurs daemons. Un daemon peut comporter plusieurs comptes, et vous pouvez inviter des membres de votre équipe avec des autorisations limitées. Tous les comptes d’un daemon partagent ses espaces de travail. Un programme distinct, Paseo Hub, démarre des agents depuis GitHub, Linear, Slack, Discord et des webhooks, ou selon des planifications. Paseo propose aussi un éditeur, des commentaires sur les diffs, les pull requests, des fonctions vocales et des plugins.

Sur un seul ordinateur, ou avec des machines auxquelles vous accédez via SSH, LeapMux n’a pas besoin de serveur distinct. Pour les machines situées derrière un NAT, et pour plusieurs personnes, vous hébergez un seul serveur. Vos appareils et les machines qui exécutent des agents s’y connectent ; chaque personne s’authentifie et dispose d’espaces de travail privés. LeapMux propose une visionneuse de fichiers, mais ni éditeur ni plugins. Il propose des onglets de navigateur qui fonctionnent aussi dans un navigateur web, des rapports enregistrés et des fenêtres flottantes.

Aucun des deux outils n’envoie de rapports d’utilisation.

## Correspondance des concepts {#how-the-concepts-map}

{{< compare-table tool="paseo" >}}

## Quand choisir Paseo {#choose-paseo-when}

- Vous souhaitez davantage d’agents. Paseo intègre 11 agents et propose un catalogue d’au moins 37 agents ACP ainsi que des fournisseurs personnalisés. LeapMux prend en charge {{< agent-provider-count >}} agents.
- Vous souhaitez des applications natives pour iOS et Android, avec la saisie vocale et des notifications push. LeapMux n’a pas d’application pour téléphone, mais fonctionne dans le navigateur d’un téléphone.
- Vous souhaitez un accès à distance sans rien héberger. Paseo exploite un relais qui ne nécessite aucun compte.
- Vous souhaitez que les membres de votre équipe voient et utilisent les mêmes espaces de travail. Les espaces de travail de LeapMux sont toujours privés.
- Vous souhaitez un éditeur, des commentaires sur les diffs et les pull requests dans la même fenêtre que l’agent.
- Vous souhaitez des agents qui démarrent depuis GitHub, Linear, Slack ou Discord, ou vous souhaitez des plugins ou un SDK TypeScript. LeapMux propose des [automatisations](/docs/automations/) planifiées ou déclenchées par une vérification sur vos machines, mais aucun webhook ni aucune intégration de messagerie.
- Vous souhaitez qu’un nouveau worktree exécute un script de préparation, ou reçoive des fichiers ignorés comme `.env`. LeapMux crée le worktree uniquement à partir de Git.
- Vous avez besoin d’une licence open source. Paseo est sous licence Apache 2.0, tandis que LeapMux est un logiciel à [code source disponible (source-available)](/docs/reference/legal/).

## Quand choisir LeapMux {#choose-leapmux-when}

- Vous souhaitez qu’un relais que vous hébergez soit le moyen normal d’accéder à une machine située derrière un NAT. Paseo peut aussi utiliser un relais que vous hébergez, mais son relais par défaut est celui qu’exploite Paseo. Dans une nouvelle installation de Paseo, le relais est désactivé.
- Vous souhaitez que plusieurs personnes utilisent un même serveur, chacune avec ses espaces de travail privés et sa propre méthode d’authentification, par exemple une clé d’accès ou l’authentification de votre entreprise.
- Vous souhaitez ajouter une machine via SSH sans y installer l’outil au préalable. Pour SSH, Paseo a besoin d’un daemon que vous avez installé et démarré sur cette machine.
- Vous souhaitez, dans un navigateur web ou sur un téléphone, des onglets de navigateur que vous contrôlez conjointement avec un agent. Les onglets de navigateur de Paseo ne fonctionnent que dans son application de bureau.
- Vous souhaitez un échange de clés qui protège aussi contre les futurs ordinateurs quantiques. LeapMux utilise un handshake hybride post-quantique, et le relais de Paseo utilise X25519. La page [Cryptographie](/docs/security/cryptography/) donne les détails.
- Vous souhaitez savoir, avant de commencer, ce qui fonctionne avec chaque agent. Chaque cellule de la [Matrice des fonctionnalités des agents](/docs/reference/agent-feature-matrix/) s’appuie sur un test de bout en bout réussi.

## Migrer depuis Paseo {#move-from-paseo}

LeapMux ouvre les worktrees de Paseo tels quels, car ce sont des worktrees Git ordinaires. La page [Migrer depuis tmux ou un autre outil](/docs/getting-started/migrating/) décrit la procédure.
