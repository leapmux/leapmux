---
title: "LeapMux et T3 Code"
description: "Comparaison de LeapMux et de T3 Code, l’interface open source pour agents de programmation : accès à distance, chiffrement, disposition et critères de choix."
weight: 5
source_blob: a226f182c308a3330793bc584a0b74459abf23a0
---

T3 Code est une interface open source pour les agents de programmation. Un serveur T3 Code s’exécute sur la machine qui contient votre code ; une application de bureau, une application web et des applications pour téléphone affichent les mêmes fils de discussion. LeapMux a une structure similaire. La différence principale est la manière d’accéder à votre machine depuis l’extérieur : vous hébergez vous-même le relais de LeapMux, et le trafic qui y passe est chiffré de bout en bout.

Les informations sur T3 Code figurant sur cette page proviennent de son site, de sa documentation et de son dépôt, consultés le {{< compare-checked >}}.

## La différence principale {#the-main-difference}

T3 Code est conçu autour d’une seule conversation à la fois. Chaque tâche est un fil de discussion, qui peut avoir son propre worktree Git, des terminaux, un navigateur et la pull request qu’il produit. Pour l’accès depuis un autre appareil, T3 Code propose T3 Connect. Ce service de son éditeur nécessite un compte et utilise un tunnel Cloudflare. La documentation de T3 Connect décrit le chiffrement de chaque connexion réseau, et non un chiffrement de votre appareil à votre machine. Sans T3 Connect, T3 Code fonctionne sur un réseau local, via Tailscale ou via SSH.

LeapMux est conçu autour de nombreux agents sur un même écran. Les onglets se partagent la fenêtre dans des tuiles divisées, des grilles et des fenêtres flottantes. Sur un seul ordinateur, il n’a besoin d’aucun serveur distinct. Pour l’accès depuis l’extérieur, vous hébergez un serveur relais, vers lequel chaque machine établit une connexion sortante. Votre application et la machine établissent un canal chiffré de bout en bout à travers le relais. La page [Modèle de confiance](/docs/security/trust-model/) indique ce que le relais peut tout de même voir.

Les deux outils configurent un hôte SSH pour vous et diffusent les onglets de navigateur depuis la machine de l’agent vers votre appareil.

## Correspondance des concepts {#how-the-concepts-map}

{{< compare-table tool="t3-code" >}}

## Quand choisir T3 Code {#choose-t3-code-when}

- Vous souhaitez des applications natives pour iOS et Android, avec une alerte lorsqu’un agent a terminé ou attend une réponse. LeapMux n’a pas d’application pour téléphone, mais fonctionne dans le navigateur d’un téléphone.
- Vous souhaitez un accès à distance sans rien héberger. T3 Connect nécessite un compte et est gratuit pour trois machines au maximum.
- Vous souhaitez relire et fusionner des pull requests, et gérer des issues, dans la même application que vos agents.
- Vous souhaitez un agent que LeapMux ne prend pas en charge. T3 Code intègre 9 agents et exécute aussi les agents du registre ACP. LeapMux prend en charge {{< agent-provider-count >}} agents.
- Vous souhaitez changer d’agent au milieu d’une conversation, par exemple passer de Claude à Codex. Dans LeapMux, chaque onglet conserve son agent, et vous transmettez le travail à un nouvel onglet.
- Vous souhaitez transférer une conversation vers une autre machine avec ses modifications non validées.
- Vous souhaitez qu’un nouveau worktree exécute un script de préparation. LeapMux crée le worktree uniquement à partir de Git.
- Vous développez des applications mobiles et vous souhaitez des simulateurs d’appareils à côté de la conversation.
- Vous avez besoin d’une licence open source. T3 Code est sous licence MIT, tandis que LeapMux est un logiciel à [code source disponible (source-available)](/docs/reference/legal/).

## Quand choisir LeapMux {#choose-leapmux-when}

- Vos agents s’exécutent sur une machine située derrière un NAT, et vous souhaitez héberger vous-même le relais, avec un chiffrement de bout en bout entre votre application et cette machine. Avec T3 Code, vous utilisez le service T3 Connect de son éditeur, ou un VPN comme Tailscale.
- Vous souhaitez voir de nombreux agents sur un même écran, côte à côte et dans des fenêtres flottantes.
- Vous souhaitez que plusieurs personnes utilisent un même serveur, chacune avec ses propres identifiants et ses espaces de travail privés. T3 Code peut partager un fil de discussion avec un invité, qui n’a pas besoin de compte. Cette fonctionnalité est expérimentale, et le lien reste valable 24 heures.
- Vous souhaitez que les approbations soient activées pour un nouvel agent. Dans T3 Code, un nouveau fil de discussion démarre avec un accès complet, et un paramètre permet de modifier ce comportement. LeapMux ne désactive jamais les approbations de lui-même, mais [quelques agents](/docs/agents/permissions/#what-a-new-agent-can-do), comme Pi, ne demandent jamais votre accord.
- Vous ne souhaitez aucun rapport d’utilisation. T3 Code envoie des événements d’utilisation, sauf si vous désactivez cette fonction, tandis que LeapMux n’en envoie aucun.
- Vous souhaitez savoir, avant de commencer, ce qui fonctionne avec chaque agent. Chaque cellule de la [Matrice des fonctionnalités des agents](/docs/reference/agent-feature-matrix/) s’appuie sur un test de bout en bout réussi.

## Migrer depuis T3 Code {#move-from-t3-code}

LeapMux ouvre les worktrees de T3 Code tels quels, car ce sont des worktrees Git ordinaires. La page [Migrer depuis tmux ou un autre outil](/docs/getting-started/migrating/) décrit la procédure.
