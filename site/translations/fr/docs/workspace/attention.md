---
title: "Onglets qui ont besoin de vous"
description: "Trouvez l’agent qui attend, quel que soit l’espace de travail, répondez dans la barre latérale, gérez la mémoire partagée et repérez au son la fin d’un tour."
type: docs
weight: 4
source_blob: 9a24adf6b8e5947f399cff3d330224dc9c8b234e
---

LeapMux répertorie les onglets qui ont besoin de vous juste en dessous du titre **Workspaces**, dans la barre latérale gauche. Cette page explique comment lire la liste, comment répondre à un agent depuis cette liste et comment masquer un élément pendant un certain temps.

## Lire la liste {#read-the-list}

La liste couvre tous vos espaces de travail non archivés. Elle commence par les éléments les plus urgents :

1. Les agents qui attendent une autorisation, une réponse ou l’approbation d’un plan.
2. Les questions sur la [mémoire partagée](#review-changes-to-memory-roles-and-launch-defaults) (dépôts distants modifiés et entrées confirmées figurant désormais dans `AGENTS.md`), les [alertes d’automatisation](/docs/automations/runs/#notifications-and-attention) et les cartes d’examen après modification pour les automatisations, les rôles, les instructions, les paramètres de la mémoire, les paramètres par défaut au démarrage et les entrées de mémoire à fort impact. Les agents continuent de travailler tant que ces éléments attendent.
3. Les erreurs, et les terminaux dont le shell s’est terminé.
4. Les tours terminés, les exécutions d’automatisation terminées réglées sur **Tell Me** et la nouvelle activité dans les terminaux. Un tour est le travail d’un agent, de votre message à sa dernière réponse.

Cliquez sur un élément pour accéder à son onglet, ou appuyez sur `⇧⌘A` / `Ctrl+Shift+A` pour passer au suivant. La liste affiche au maximum quatre éléments. Cliquez sur **Show N More** pour voir les autres.

La liste n’affiche ni les erreurs ni les nouveautés d’un onglet affiché à l’écran. Elle ignore aussi les [onglets en sourdine et les onglets délégués](/docs/workspace/tabs/#tab-notifications), sauf lorsqu’un onglet enfant délégué a une demande d’approbation ou une question en attente et que son parent s’arrête ou reste inactif, ou lorsqu’une [exécution d’automatisation](/docs/automations/runs/#notifications-and-attention) attend votre réponse.

Cliquez sur la cloche à côté de **Workspaces** pour masquer ou afficher la liste. La cloche disparaît lorsque la liste est vide.

## Répondre à un agent {#answer-an-agent}

Pour une demande d’autorisation, l’élément affiche la commande ou le fichier. Cliquez sur **Allow** ou sur **Deny** pour y répondre. La flèche à côté de **Allow** ouvre un menu. Les commandes de ce menu autorisent l’action, puis changent le mode d’autorisation de la session. La section [Répondre depuis la barre latérale](/docs/agents/permissions/#answer-from-the-sidebar) explique chaque bouton.

**Review…** remplace **Allow** lorsque le texte est trop long pour la liste, et chaque fois que l’agent veut modifier un fichier. Ce bouton ouvre une boîte de dialogue avec le texte complet ou la modification. C’est là que vous autorisez ou refusez l’action.

Pour une question ou un plan, cliquez sur l’élément et répondez dans la discussion.

## Examiner les modifications de la mémoire, des rôles et des paramètres par défaut au démarrage {#review-changes-to-memory-roles-and-launch-defaults}

Lorsqu’un agent crée, modifie ou supprime un rôle, ou modifie des instructions, les paramètres de la mémoire, les [paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults) ou une entrée de mémoire à fort impact (**You**, **Role**, **Confirmed**, un déplacement vers **You** ou vers un **Role**, ou une modification de nettoyage liée à une branche supprimée), la modification s’applique immédiatement et publie une carte d’examen ici, même lorsque la mémoire partagée est désactivée. Ces cartes suivent le même modèle d’examen après modification que les automatisations :

- **Review…** ouvre une boîte de dialogue qui affiche l’état actuel, les modifications cumulées depuis la version 1 et chaque version antérieure avec son propre bouton **Restore**.
- **Restore** (ou **Restore…** lorsqu’il existe plusieurs versions antérieures) revient à une version antérieure. Restaurer un **Deleted Role** restaure à la fois le rôle et toutes les entrées supprimées avec lui.
- **Delete** supprime une entrée ou un rôle nouvellement créé (en ouvrant d’abord **Review…** lorsqu’un nouveau rôle possède déjà des entrées ou a reçu des modifications ultérieures).
- **×** (Dismiss) retire la carte et conserve l’état actuel ; **Snooze** masque la carte jusqu’à son échéance ou jusqu’à ce qu’un agent modifie de nouveau la même cible. Vous seul pouvez retirer ou reporter une carte.
- Les cartes qui sélectionnent **Bypass** ou un agent qui s’exécute sans demander votre accord affichent un avertissement ambre dans la barre latérale et dans **Review…**.

{{< screenshot src="launch-defaults-approval-dialog" alt="La boîte de dialogue d’examen de Launch defaults modifiés, affichant l’avertissement Bypass, le tableau des valeurs actuelles pour New agent tabs, Agents that an agent opens et New automations, Earlier versions avec Restore, ainsi que Dismiss." caption="Dans Review…, Changed Launch Defaults affiche l’avertissement Bypass, les paramètres par défaut actuels et un bouton Restore pour chaque version." >}}

LeapMux pose aussi ici deux questions avant modification lorsque la mémoire partagée est activée : s’il faut supprimer une entrée confirmée que `AGENTS.md` contient désormais sur la branche par défaut (**Keep** / **Delete**), et s’il faut conserver la mémoire d’un dépôt dont le dépôt distant Git a changé (**Start Empty** / **Review…**). Consultez la section [Examiner ce que les agents modifient](/docs/workspace/shared-memory/#review-what-agents-change).

## Masquer ou retirer un élément {#hide-or-remove-an-item}

- L’icône de réveil, **Snooze for 30 Minutes**, masque une demande pendant 30 minutes. La flèche à côté propose aussi **2 Hours** et **Until Tomorrow at 9:00**. L’élément réapparaît plus tôt si un nouvel événement se produit dans l’onglet. L’agent ne s’aperçoit pas que vous avez reporté la demande, et il attend toujours votre réponse.
- **×** retire un élément qui ne vous demande rien. Une demande ou une question reste dans la liste jusqu’à ce que quelqu’un y réponde ou que l’agent l’annule.
- **Clear Done** retire de la liste les tours terminés et la nouvelle activité. Un élément que vous avez masqué avec **Snooze** réapparaît tout de même. Ce bouton apparaît lorsque la liste contient plus de quatre éléments et au moins un tour terminé, et qu’elle est dépliée ou ne contient que des tours terminés au-delà des quatre premiers.

## Voir ce que vous n’avez pas encore relu {#see-what-you-did-not-review}

Lorsqu’au moins trois espaces de travail contiennent des modifications que vous n’avez pas [marquées comme vues](/docs/guides/review-a-change/), une note sous **In Progress** indique le nombre de lignes qu’il vous reste à relire. Cliquez sur la note, puis choisissez un espace de travail pour ouvrir la liste de ses fichiers modifiés. Un [espace de travail épinglé](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) n’est pas pris en compte.

## Entendre un son à la fin d’un tour {#hear-when-a-turn-ends}

LeapMux émet un son lorsqu’un agent termine un tour, attend votre réponse ou s’arrête. Un [onglet en sourdine](/docs/workspace/tabs/#tab-notifications) n’émet aucun son, et un onglet délégué n’en émet un que lorsqu’une demande d’approbation ou une question de cet onglet nécessite votre réponse. **Preferences → Notifications → Turn-end sound** permet de changer ce son. Une cloche barrée à côté de **Workspaces** signifie que le son est désactivé.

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

Les cartes d’examen et les questions sur la mémoire ont leurs propres commandes : `leapmux memory notices` répertorie les cartes d’examen actives, `leapmux memory dismiss <notice>`, `revert <notice>` et `snooze <notice>` permettent d’agir sur elles, `leapmux role restore <role>` restaure un rôle et ses entrées supprimées, et `leapmux memory requests`, `approve`, `deny` et `snooze` traitent les questions liées à un changement de dépôt distant ou à une correspondance de fichier.

`leapmux tab list --attention` affiche aussi les [onglets en sourdine et les onglets délégués](/docs/workspace/tabs/#tab-notifications), que la liste de la barre latérale ignore. Ajoutez `--json` pour voir le mode de chaque onglet.

## Pages associées {#related}

- [Autorisations et approbations](/docs/agents/permissions/) : décidez de la fréquence à laquelle un agent demande votre accord.
- [Espaces de travail](/docs/workspace/workspaces/) : trouvez un onglet dans la barre latérale et regroupez vos espaces de travail par dépôt.
- [Raccourcis clavier](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) : trouvez une demande d’approbation, un onglet ou un fichier avec la palette de commandes.
