---
title: "LeapMux et Herdr"
description: "Comparaison de LeapMux et de Herdr, l’application et le multiplexeur open source pour agents : discussion ou terminal, relais ou SSH, et critères de choix."
weight: 3
source_blob: 136d56d0c3b2e8554c47a2eb33e291105f50d33e
---

Herdr est un ensemble de programmes open source pour les agents de programmation exécutés dans un terminal. L’application Herdr est une application de bureau native. Herdr TUI est un programme distinct et plus ancien, qui s’exécute dans un terminal. LeapMux remplit un rôle similaire d’une autre manière : il utilise le protocole de chaque agent et accède aux machines situées derrière un NAT au moyen d’un relais que vous hébergez.

Les informations sur Herdr figurant sur cette page proviennent de son site, de sa documentation et de ses dépôts, consultés le {{< compare-checked >}}.

## La différence principale {#the-main-difference}

Herdr exécute chaque agent dans un véritable terminal et conserve l’interface de l’agent telle quelle. Il accède aux autres machines via SSH, sans compte ni relais. Un agent peut réécrire la disposition, les panneaux et les menus de l’application Herdr.

LeapMux présente une même interface de discussion pour tous les agents, avec le diff de chaque modification et les demandes d’approbation des agents qui en émettent. Il se connecte aussi à d’autres machines via SSH sans compte. Lorsqu’une machine se trouve derrière un NAT, elle établit une connexion sortante vers un serveur relais que vous hébergez. Le trafic qui passe par le relais est chiffré de bout en bout, et la page [Modèle de confiance](/docs/security/trust-model/) indique ce que le relais peut tout de même voir.

Les deux outils configurent un hôte SSH pour vous et y gardent les agents actifs lorsque votre ordinateur se met en veille.

## Correspondance des concepts {#how-the-concepts-map}

{{< compare-table tool="herdr" >}}

## Quand choisir Herdr {#choose-herdr-when}

- Vous souhaitez que chaque agent conserve sa propre interface de terminal, sans modification.
- Vous souhaitez une application pour iPhone, iPad ou Android, avec la dictée vocale et une liste des agents qui ont besoin de vous. LeapMux n’a pas d’application pour téléphone, mais fonctionne dans le navigateur d’un téléphone.
- Vous souhaitez que le téléphone se connecte directement à chaque machine via SSH, sans serveur intermédiaire. Un téléphone accède à LeapMux par l’adresse web de votre serveur LeapMux.
- Vous souhaitez modifier le client lui-même, au moyen de dispositions et de mods écrits par un agent, ou de plugins de Herdr TUI.
- Vous avez besoin d’une licence open source. Herdr est sous licence Apache 2.0, tandis que LeapMux est un logiciel à [code source disponible (source-available)](/docs/reference/legal/).

## Quand choisir LeapMux {#choose-leapmux-when}

- Vous souhaitez une même interface de discussion pour {{< agent-provider-count >}} agents, avec des diffs que vous pouvez citer à l’agent.
- Vos agents s’exécutent sur une machine située derrière un NAT, et vous ne souhaitez pas y ouvrir de port SSH.
- Vous souhaitez l’interface complète dans un navigateur, sans rien installer sur l’ordinateur que vous avez devant vous.
- Vous souhaitez que plusieurs personnes utilisent un même serveur, chacune avec ses propres identifiants et ses espaces de travail privés.
- Vous souhaitez des onglets de navigateur que vous contrôlez conjointement avec un agent, et des rapports conservés sous forme d’[artefacts](/docs/workspace/artifacts/).
- Vous souhaitez écrire un script qui impose un schéma JSON à la réponse d’un agent. Les deux outils proposent des commandes qui attendent un agent et affichent du JSON.
- Vous ne souhaitez aucun rapport d’utilisation. L’application Herdr envoie un rapport anonyme par jour, sauf si vous désactivez cette fonction, tandis que LeapMux n’en envoie aucun.

## Migrer depuis Herdr {#move-from-herdr}

LeapMux ouvre les worktrees de Herdr tels quels, car ce sont des worktrees Git ordinaires. La page [Migrer depuis tmux ou un autre outil](/docs/getting-started/migrating/) décrit la procédure.
