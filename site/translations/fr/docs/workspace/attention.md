---
title: "Onglets qui ont besoin de vous"
description: "Trouvez l’agent qui attend, quel que soit l’espace de travail, répondez dans la barre latérale, gérez la mémoire partagée et repérez au son la fin d’un tour."
type: docs
weight: 4
source_blob: 41b4c8deae10f8690a37ffd834ee7034423d9d23
---

LeapMux répertorie les onglets qui ont besoin de vous juste en dessous du titre **Workspaces**, dans la barre latérale gauche. Cette page explique comment lire la liste, comment répondre à un agent depuis cette liste et comment masquer un élément pendant un certain temps.

## Lire la liste {#read-the-list}

La liste couvre tous vos espaces de travail non archivés. Elle commence par les éléments les plus urgents :

1. Les agents qui attendent une autorisation, une réponse ou l’approbation d’un plan.
2. Les questions sur la [mémoire partagée](#answer-a-question-about-the-memory). Les agents continuent de travailler tant que ces questions attendent.
3. Les erreurs, et les terminaux dont le shell s’est terminé.
4. Les tours terminés et la nouvelle activité dans les terminaux. Un tour est le travail d’un agent, de votre message à sa dernière réponse.

Cliquez sur un élément pour accéder à son onglet, ou appuyez sur `⇧⌘A` / `Ctrl+Shift+A` pour passer au suivant. La liste affiche au maximum quatre éléments. Cliquez sur **Show N More** pour voir les autres.

La liste n’affiche ni les erreurs ni les nouveautés d’un onglet affiché à l’écran. Elle n’affiche pas non plus les tours terminés d’un [onglet enfant](/docs/workspace/open-a-tab/#open-a-child-tab).

Cliquez sur la cloche à côté de **Workspaces** pour masquer ou afficher la liste. La cloche disparaît lorsque la liste est vide.

## Répondre à un agent {#answer-an-agent}

Pour une demande d’autorisation, l’élément affiche la commande ou le fichier. Cliquez sur **Allow** ou sur **Deny** pour y répondre. La flèche à côté de **Allow** ouvre un menu. Les commandes de ce menu autorisent l’action, puis changent le mode d’autorisation de la session. La section [Répondre depuis la barre latérale](/docs/agents/permissions/#answer-from-the-sidebar) explique chaque bouton.

Pour une question ou un plan, cliquez sur l’élément et répondez dans la discussion.

## Répondre à une question sur la mémoire {#answer-a-question-about-the-memory}

Dans le mode **Smart** de la mémoire, un agent demande votre accord avant d’ajouter une entrée pour tous les agents ou pour un rôle, et avant de modifier une entrée que vous avez confirmée. L’élément affiche le nouveau texte, ainsi que le texte actuel s’il s’agit d’une modification.

- **Allow** enregistre la modification, et **Deny** la refuse.
- La flèche à côté de **Allow** propose deux autres choix. **Edit Before Allowing…** vous permet de corriger d’abord le texte. **Allow for This Workspace Only** enregistre le texte pour les agents de cet espace de travail, et rien ne change pour les autres agents.
- Pour savoir pourquoi l’agent pose la question, ou pour refuser en donnant une raison, cliquez sur l’élément.

LeapMux lui-même pose une question dans deux autres cas : pour savoir s’il doit conserver une entrée confirmée que `AGENTS.md` contient désormais, et pour savoir s’il doit conserver la mémoire d’un dépôt dont le dépôt distant a changé. La section [Décider de ce que les agents peuvent modifier](/docs/workspace/shared-memory/#decide-what-agents-may-change) explique comment recevoir moins de questions de ce type.

## Masquer ou retirer un élément {#hide-or-remove-an-item}

- L’icône de réveil, **Snooze for 30 Minutes**, masque une demande pendant 30 minutes. La flèche à côté propose aussi **2 Hours** et **Until Tomorrow at 9:00**. L’élément réapparaît plus tôt si un nouvel événement se produit dans l’onglet. L’agent ne s’aperçoit pas que vous avez reporté la demande, et il attend toujours votre réponse.
- **×** retire un élément qui ne vous demande rien. Une demande ou une question reste dans la liste jusqu’à ce que quelqu’un y réponde ou que l’agent l’annule.
- **Clear Done** retire de la liste les tours terminés et la nouvelle activité. Un élément que vous avez masqué avec **Snooze** réapparaît tout de même. Ce bouton apparaît lorsque la liste contient plus de quatre éléments.

## Voir ce que vous n’avez pas encore relu {#see-what-you-did-not-review}

Lorsqu’au moins trois espaces de travail contiennent des modifications que vous n’avez pas [marquées comme vues](/docs/guides/review-a-change/), une note sous **In Progress** indique le nombre de lignes qu’il vous reste à relire. Cliquez sur la note, puis choisissez un espace de travail pour ouvrir la liste de ses fichiers modifiés. Un [espace de travail épinglé](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) n’est pas pris en compte.

## Entendre un son à la fin d’un tour {#hear-when-a-turn-ends}

LeapMux émet un son lorsqu’un agent termine un tour, attend votre réponse ou s’arrête. **Preferences → Notifications → Turn-end sound** permet de changer ce son. Une cloche barrée à côté de **Workspaces** signifie que le son est désactivé.

Seule la fenêtre que vous avez utilisée en dernier émet le son. Chaque onglet du navigateur web et chaque fenêtre de l’application de bureau compte comme une fenêtre, quel que soit l’espace de travail affiché. Pour qu’un appareil reste silencieux, effectuez les étapes suivantes sur cet appareil :

1. Ouvrez **Preferences → Notifications**.
2. Cliquez sur **Account default** à côté de **Turn-end sound**, et choisissez **Override on This Device**. Sans cette étape, votre prochain choix s’applique à tous vos appareils.
3. Choisissez **None**.

## Utiliser la ligne de commande {#use-the-command-line}

Affichez la liste, masquez l’élément d’un onglet pendant deux heures ou retirez cet élément :

```sh
leapmux tab list --attention
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

Les questions sur la mémoire ont leurs propres commandes : `leapmux memory requests` les répertorie, et `leapmux memory approve <change>`, `deny` et `snooze` permettent d’y répondre ou de les masquer.

`leapmux tab list --attention` affiche aussi les tours terminés des onglets enfants. Ces tours n’apparaissent pas dans la barre latérale.

## Pages associées {#related}

- [Autorisations et approbations](/docs/agents/permissions/) : décidez de la fréquence à laquelle un agent demande votre accord.
- [Espaces de travail](/docs/workspace/workspaces/) : trouvez un onglet dans la barre latérale et regroupez vos espaces de travail par dépôt.
- [Raccourcis clavier](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) : trouvez une demande d’approbation, un onglet ou un fichier avec la palette de commandes.
