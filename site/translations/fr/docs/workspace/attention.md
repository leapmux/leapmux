---
title: "Onglets qui ont besoin de vous"
description: "Agents en attente dans tous vos espaces de travail, approbations dans la barre latérale, examen des modifications et coupure du son de fin de tour par appareil."
type: docs
weight: 4
source_blob: 771e5d95040ec7f7fbebaa9d82958d20bb0f943b
---

Regardez sous **Workspaces** dans la barre latérale gauche pour voir quels agents attendent une réponse. Vous pouvez y approuver une commande sans quitter la discussion que vous lisez.

{{< screenshot src="attention-list" alt="Sous Workspaces, Check retries demande l’autorisation d’exécuter go test ./... dans Refunds. Trace retention attend une réponse dans Telemetry." caption="Cliquez sur Allow ou Deny pour autoriser ou refuser la commande. Cliquez sur Trace retention pour répondre à la question dans la discussion." >}}

## Lire la liste {#read-the-list}

Cliquez sur un onglet dans la liste pour l’ouvrir, ou appuyez sur `⌘J` / `Ctrl+J` pour passer à l’onglet suivant de la liste. Sous Windows ou Linux, si un terminal a le focus, appuyez sur `Ctrl+Shift+J`. Le raccourci ignore les éléments sans onglet, comme les questions sur la mémoire partagée.

La cloche à côté de **Workspaces** indique le nombre d’éléments. Cliquez sur la cloche pour masquer ou afficher la liste. La cloche disparaît lorsque la liste est vide.

La liste couvre tous les espaces de travail non archivés. Elle affiche d’abord jusqu’à quatre éléments. Cliquez sur **Show N More** pour voir les autres.

| Ordre | Éléments affichés |
| --- | --- |
| 1 | Agents qui attendent une autorisation, une réponse ou l’approbation d’un plan |
| 2 | [Questions sur la mémoire partagée](#review-changes-to-memory-roles-and-launch-defaults), [alertes d’automatisation](/docs/automations/runs/#notifications-and-attention) et cartes d’examen des modifications apportées par les agents |
| 3 | Erreurs et terminaux dont le shell s’est arrêté |
| 4 | Tours terminés, exécutions d’automatisation terminées avec l’option **Tell Me** et nouvelles sorties des terminaux |

Un tour commence avec votre message et se termine avec la dernière réponse de l’agent. Si un onglet est déjà visible à l’écran, la liste n’affiche ni ses erreurs ni ses mises à jour. Les demandes qui nécessitent votre réponse restent visibles.

La liste ignore normalement les [onglets en sourdine et les onglets délégués](/docs/workspace/tabs/#tab-notifications). Vous pouvez toutefois avoir à répondre dans deux cas.

- L’onglet parent s’arrête ou reste inactif alors qu’un onglet enfant délégué attend une autorisation ou une réponse.
- Une [exécution d’automatisation](/docs/automations/runs/#notifications-and-attention) attend votre réponse, même si vous avez mis son onglet en sourdine.

## Ouvrir Overview {#open-overview}

Appuyez sur `⇧⌘O` / `Ctrl+Shift+O`, choisissez **Toggle Overview** dans la palette de commandes ou choisissez **Overview** dans le menu de la section des espaces de travail. Choisissez **Current Workspace** ou **All Workspaces** pour changer la portée de la vue.

Cliquez sur **Open in Tab** pour garder la vue Overview à côté de votre travail. L’onglet conserve la portée et la période que vous avez choisies.

Overview réunit les éléments qui requièrent votre attention, les agents au travail et un résumé de l’activité récente. Dans **Since you were away (digest)**, choisissez **Last Visit**, **1h**, **24h** ou **7d**. Le résumé compte les tours terminés, les tâches et les exécutions d’automatisations, et inclut l’utilisation enregistrée par les Workers connectés.

{{< screenshot src="workspace-overview" alt="Overview avec les sections Needs attention, Active & working et Since you were away (digest)." >}}

En ligne de commande, utilisez `leapmux tree` pour consulter l’état actuel et `leapmux digest --since 24h` pour l’activité récente.

## Répondre à un agent {#answer-an-agent}

Lisez la commande ou le nom du fichier sous le titre de l’onglet avant de prendre votre décision.

- **Allow** autorise l’action. **Deny** la refuse. **Deny & Stop** la refuse et met aussi fin au tour.
- La flèche à côté du bouton **Allow** propose plusieurs façons d’autoriser l’action et de changer le mode d’autorisation pour le reste de la session.
- **Review…** remplace **Allow** lorsqu’un agent veut modifier un fichier ou que la barre latérale ne peut pas afficher la demande en entier. Examinez la demande dans la boîte de dialogue avant de prendre votre décision. Si LeapMux ne dispose pas de tous les arguments, cliquez sur **Open Chat**.

Pour une question ou un plan, cliquez sur le titre de l’onglet et répondez dans la discussion. Consultez la section [Répondre depuis la barre latérale](/docs/agents/permissions/#answer-from-the-sidebar) pour connaître la portée de chaque approbation.

## Examiner les modifications de la mémoire, des rôles et des paramètres par défaut au démarrage {#review-changes-to-memory-roles-and-launch-defaults}

Lorsqu’une carte d’examen apparaît, la modification a déjà pris effet. L’agent peut continuer à travailler pendant que vous examinez la modification.

Une carte apparaît lorsqu’un agent modifie un rôle, des instructions, les paramètres de la mémoire ou les [paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults), même si la mémoire partagée est désactivée. Des cartes apparaissent aussi pour les [modifications à fort impact des entrées de la mémoire](/docs/workspace/shared-memory/#review-what-agents-change) et les [modifications des automatisations](/docs/automations/runs/#when-an-agent-changes-an-automation).

Cliquez sur **Review…** pour comparer l’état actuel à la version 1 et examiner les versions antérieures. Si la modification sélectionne **Bypass** ou un agent qui s’exécute sans demander votre accord, un avertissement ambre apparaît sur la carte et dans la boîte de dialogue.

{{< screenshot src="launch-defaults-approval-dialog" alt="Changed Launch Defaults avec un avertissement ambre pour Bypass, les paramètres par défaut actuels et un bouton Restore pour chaque version antérieure" caption="Vérifiez les autorisations actuelles avant de décider si vous souhaitez restaurer une version antérieure." >}}

Vous seul pouvez retirer ou reporter une carte d’examen. Vous ne pouvez pas reporter une carte **Deleted Automation**. Si vous retirez la carte d’examen d’une automatisation, les versions antérieures enregistrées pour cette modification sont supprimées.

- Pour conserver la modification, cliquez sur **×** sur la carte ou sur **Dismiss** dans la boîte de dialogue.
- Pour annuler une modification, cliquez sur **Restore**. Si plusieurs versions antérieures sont disponibles, cliquez sur **Restore…** et choisissez-en une. La restauration d’un rôle supprimé rétablit aussi les entrées supprimées avec ce rôle.
- Pour supprimer une nouvelle entrée ou un nouveau rôle, cliquez sur **Delete**. Si un nouveau rôle contient déjà des entrées ou a été modifié depuis sa création, la boîte de dialogue d’examen s’ouvre d’abord.

Lorsque la mémoire partagée est activée, LeapMux attend votre réponse avant toute modification dans deux cas.

- Si un agent a lancé la tâche d’ajout d’une entrée confirmée à `AGENTS.md` ou à `CLAUDE.md`, LeapMux vous demande quoi faire une fois le texte intégré à la branche par défaut. Choisissez **Keep** ou **Delete** pour l’entrée de la mémoire. Le fichier reste inchangé.
- Si un checkout Git pointe vers un autre dépôt distant, choisissez **Start Empty** ou cliquez sur **Review…** pour comparer les dépôts avant de conserver la mémoire partagée.

## Masquer ou retirer un élément {#hide-or-remove-an-item}

Cliquez sur l’icône de réveil pour masquer une demande pendant 30 minutes. Pour choisir une autre durée, cliquez sur la flèche à côté du réveil et choisissez **2 Hours** ou **Until Tomorrow at 9:00**.

{{< screenshot src="attention-snooze" alt="Le menu du réveil de Trace retention propose 30 Minutes, 2 Hours et Until Tomorrow at 9:00" caption="Le report masque la demande. L’agent attend toujours votre réponse." >}}

Un élément reporté peut réapparaître plus tôt si un nouvel événement se produit dans l’onglet ou si un agent modifie de nouveau cet élément.

- Cliquez sur **×** pour retirer une mise à jour de la liste. Une demande reste dans la liste jusqu’à ce que quelqu’un y réponde ou que l’agent l’annule.
- Cliquez sur **Clear Done** pour retirer de la liste les tours terminés et les nouvelles sorties des terminaux. Les éléments reportés réapparaissent tout de même.

**Clear Done** apparaît lorsque la liste contient plus de quatre éléments, dont au moins un tour terminé ou une nouvelle sortie de terminal. Si la liste masque un élément d’un autre type, cliquez d’abord sur **Show N More**.

## Voir ce que vous n’avez pas encore relu {#see-what-you-did-not-review}

Lorsqu’au moins trois espaces de travail contiennent des modifications que vous n’avez pas [marquées comme vues](/docs/guides/review-a-change/), une note dans la section **Workspaces** indique le nombre de lignes qu’il vous reste à relire. Cliquez sur la note, puis choisissez un espace de travail pour voir ses fichiers modifiés. Les [espaces de travail épinglés](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) ne sont pas pris en compte.

## Entendre un son à la fin d’un tour {#hear-when-a-turn-ends}

LeapMux peut émettre un son lorsqu’un agent termine un tour, attend une réponse ou s’arrête. Ce son ne retentit que dans la dernière fenêtre utilisée (onglet du navigateur ou fenêtre de l’application de bureau), au maximum une fois par minute.

Un onglet en sourdine reste silencieux. Un onglet délégué n’émet un son que si une demande d’approbation ou une question nécessite votre réponse. Consultez la section [Notifications](/docs/preferences/settings/#notifications) pour connaître les autres cas où LeapMux reste silencieux.

Une cloche barrée à côté de **Workspaces** indique que le son est désactivé. Pour couper le son sur un seul appareil, modifiez le paramètre sur cet appareil.

1. Ouvrez **Preferences → Notifications**.
2. À côté de **Turn-end sound**, cliquez sur **Account default** et choisissez **Override on This Device**. Si vous omettez cette étape, vous modifiez le son pour l’ensemble du compte.
3. Choisissez **None**.

{{< screenshot src="attention-sound" alt="Le menu Account default à côté de Turn-end sound propose Use Account Default et Override on This Device" caption="Choisissez Override on This Device avant de sélectionner None." >}}

## Utiliser la ligne de commande {#use-the-command-line}

Affichez la liste des onglets qui ont besoin de vous. La commande inclut les onglets en sourdine et les onglets délégués, mais ignore ceux dont vous avez reporté la notification. Ajoutez `--json` pour voir le mode de notification de chaque onglet.

```sh
leapmux tab list --attention
```

Remplacez `<tab>` par l’ID d’un onglet. La première commande reporte de deux heures la notification de cet onglet. La seconde retire une mise à jour de la liste. Vous ne pouvez pas retirer une demande qui attend encore une réponse.

```sh
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

Utilisez ces [commandes](/docs/reference/commands/memory/) pour les questions et les cartes d’examen concernant la mémoire partagée, les rôles et les paramètres par défaut au démarrage. Les cartes d’examen des automatisations ont [leurs propres commandes](/docs/reference/commands/automations/).

| Tâche | Commande |
| --- | --- |
| Afficher la liste des cartes d’examen | `leapmux memory notices` |
| Retirer une carte ou annuler une modification | `leapmux memory dismiss <notice>` ou `leapmux memory revert <notice>` |
| Restaurer un rôle supprimé et ses entrées | `leapmux role restore <role>` |
| Afficher la liste des questions | `leapmux memory requests` |
| Répondre à une question | `leapmux memory approve <change>` ou `leapmux memory deny <change>` |
| Reporter une carte ou une question | `leapmux memory snooze <id>` |

## Pages associées {#related}

- [Autorisations et approbations](/docs/agents/permissions/) : décidez de la fréquence à laquelle un agent demande votre accord.
- [Espaces de travail](/docs/workspace/workspaces/) : trouvez un onglet dans la barre latérale et regroupez vos espaces de travail par dépôt.
- [Raccourcis clavier](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) : trouvez une demande d’approbation, un onglet ou un fichier avec la palette de commandes.
