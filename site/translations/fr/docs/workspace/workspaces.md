---
title: "Espaces de travail"
description: "Créez, archivez ou supprimez un espace de travail, utilisez-le sur plusieurs appareils, trouvez l’onglet qui a besoin de vous et épinglez un dépôt."
type: docs
weight: 1
source_blob: 3b83e516b2926382b25b0139a6c37a1337afd93a
---

Un **espace de travail** contient les onglets d’un même travail, comme une fonctionnalité ou la correction d’un bug. Cette page explique comment créer un espace de travail, comment y trouver un onglet et comment archiver ou supprimer un espace de travail dont vous n’avez plus besoin.

Vous consultez un seul espace de travail à la fois. Les agents et les terminaux de vos autres espaces de travail continuent de s’exécuter. Un espace de travail appartient à votre compte, et vous ne pouvez pas le partager avec une autre personne.

## Créer un espace de travail {#create-a-workspace}

1. Ouvrez le menu **`⋯`** à côté de **Workspaces** dans la barre latérale gauche.
2. Choisissez **New Workspace…**, ou appuyez sur `⌥⌘N` / `Ctrl+Alt+N`.
3. Conservez le titre suggéré, ou saisissez le vôtre. Le [Hub](/docs/getting-started/how-it-works/) peut lire le titre : n’y indiquez donc ni secret ni chemin privé.
4. Cliquez sur **Create**.

Le nouvel espace de travail s’ouvre et affiche le lanceur. Il s’agit du formulaire dans lequel vous [ouvrez le premier onglet](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-section-menu" alt="Menu de la section Workspaces avec New Workspace, quatre dépôts sous New Workspace In, Filter Workspaces, Sort By, Collapse All, Expand All et Locate Active Tab" caption="Le menu à côté de Workspaces." >}}

Il existe deux méthodes plus rapides :

- **Depuis le lanceur :** lorsque vous n’avez aucun espace de travail ouvert, LeapMux affiche le lanceur sous le titre **Start a Workspace**. Ouvrez-y un onglet. LeapMux crée l’espace de travail et lui donne un titre composé de trois mots aléatoires.
- **Dans un dépôt :** choisissez un dépôt sous **New Workspace In** dans le même menu, et cliquez sur **Create**. Le lanceur démarre alors dans ce dossier, avec le [mode Git](/docs/workspace/worktrees-and-branches/#the-five-git-modes) que vous y avez utilisé en dernier. Le menu répertorie jusqu’à huit dépôts utilisés par vos onglets ouverts.

## Se repérer dans la barre latérale {#find-your-way-in-the-sidebar}

Sous chaque espace de travail, la barre latérale regroupe les onglets par emplacement :

- Un **checkout** est une copie de travail d’un dépôt. Sa ligne affiche le dépôt et la branche, par exemple `payments-api · main`.
- Un **dossier** sans Git affiche son chemin.
- **Viewers** contient les onglets qui n’appartiennent à aucun dossier, comme une image.

{{< screenshot src="sidebar-workspaces" alt="Barre latérale gauche avec trois espaces de travail, dont un ouvert avec trois checkouts et leurs onglets, la section Archived, deux Workers et la section Usage" caption="Chaque espace de travail répertorie ses onglets sous le dépôt et la branche qu’ils utilisent." >}}

Une coche indique l’onglet que vous consultez. Le badge à droite de chaque espace de travail indique le nombre d’onglets ouverts. **No tabs** signifie qu’un checkout ou un dossier est encore épinglé dans cet espace de travail. **Empty** signifie qu’il n’y a ni onglet ouvert ni élément épinglé.

| Votre objectif | Procédure |
| --- | --- |
| Accéder à un espace de travail | Cliquez sur son titre |
| Accéder à un onglet de n’importe quel espace de travail | Cliquez sur l’onglet |
| Afficher l’onglet actuel dans la barre latérale | Cliquez sur le réticule à côté de **Workspaces** |
| Afficher un autre onglet de la barre d’onglets dans la barre latérale | Faites un clic droit sur l’onglet, et choisissez **Locate in Sidebar** |
| Renommer un espace de travail | Double-cliquez sur son titre |
| Ouvrir le menu d’une ligne | Cliquez sur **`⋯`**, ou faites un clic droit sur la ligne |
| Masquer les espaces de travail dont vous n’avez pas besoin pour l’instant | Choisissez **Filter Workspaces** dans le menu de **Workspaces**, et saisissez une partie du titre |
| Changer l’ordre | Choisissez **Sort By** dans le menu de **Workspaces** |

Pour ranger les espaces de travail dans l’ordre de votre choix, conservez **Sort By → Manual** et faites glisser une ligne. Vous ne pouvez pas faire glisser une ligne vers une autre position lorsqu’un filtre ou un autre ordre de tri est actif.

## Voir quels onglets ont besoin de vous {#see-which-tabs-need-you}

LeapMux affiche une liste des nouveautés sous le titre **Workspaces**. Elle couvre tous vos espaces de travail non archivés et commence par les éléments les plus urgents :

1. Les agents qui attendent une autorisation, une réponse ou l’approbation d’un plan.
2. Les erreurs, et les terminaux dont le shell s’est terminé.
3. Les tours terminés et la nouvelle activité dans les terminaux. Un tour est le travail d’un agent, de votre message à sa dernière réponse.

Cliquez sur un élément pour accéder à son onglet, ou appuyez sur `⇧⌘A` / `Ctrl+Shift+A` pour passer au suivant. La liste affiche deux éléments. Cliquez sur **Show N More** pour voir les autres.

Une demande reste dans la liste jusqu’à ce que vous y répondiez ou que l’agent l’annule. Pour retirer un autre élément, cliquez sur **×**. Lorsque la liste contient plus de deux éléments, **Clear Done** retire tous les éléments du troisième groupe.

La liste n’affiche ni les erreurs ni les nouveautés d’un onglet affiché à l’écran. Elle ignore aussi les [onglets en sourdine et les onglets délégués](/docs/workspace/tabs/#tab-notifications), sauf lorsqu’un onglet enfant délégué a une demande d’approbation ou une question en attente et que son parent s’arrête ou reste inactif.

Cliquez sur la cloche à côté de **Workspaces** pour masquer ou afficher la liste. La cloche disparaît lorsque la liste est vide. Une cloche barrée signifie que le son de fin de tour est désactivé.

## Épingler un dépôt ou un dossier {#pin-a-repository-or-a-folder}

La barre latérale n’affiche un checkout que tant qu’un onglet l’utilise. Épinglez le checkout pour conserver sa ligne après la fermeture du dernier onglet.

1. Ouvrez le menu **`⋯`** du checkout ou du dossier dans la barre latérale.
2. Choisissez **Pin Checkout** ou **Pin Folder**. La ligne affiche une épingle.

{{< screenshot src="checkout-pins" alt="Menu de la barre latérale pour un checkout épinglé, avec New Tab Here, Inspect Changes, Unpin et les commandes de branche et de worktree" caption="Le menu d’un checkout épinglé." >}}

Le menu d’un checkout épinglé contient les commandes suivantes :

- **New Tab Here** ouvre le lanceur pour cet emplacement. Cette commande est disponible sur chaque ligne.
- **Inspect Changes** affiche les fichiers modifiés du checkout dans la section **Files**. Aucun onglet ouvert n’est nécessaire.
- **Unpin** retire l’épingle. Cette commande ne modifie aucun fichier et ne ferme aucun onglet.

Un checkout épinglé le reste lorsque vous changez sa branche. Une épingle ne donne pas à vos agents l’accès au dossier.

Vous pouvez aussi épingler un dépôt lorsque vous créez un espace de travail pour celui-ci. Cochez **Pin this checkout** dans la boîte de dialogue.

{{< screenshot src="new-workspace-dialog" alt="Boîte de dialogue New Workspace avec le titre Rate limit middleware, le chemin d’un dépôt et la case à cocher Pin this checkout" caption="La boîte de dialogue n’affiche le chemin et l’épingle que si vous avez choisi un dépôt dans le menu." >}}

## Archiver ou supprimer un espace de travail {#archive-or-delete-a-workspace}

Archivez un espace de travail lorsque vous souhaitez conserver l’historique de ses discussions. Supprimez l’espace de travail lorsque vous n’avez pas besoin de cet historique.

| | **Archive** | **Delete** |
| --- | --- | --- |
| Agents et terminaux en cours d’exécution | S’arrêtent | S’arrêtent |
| Onglets, historique des discussions et disposition | Conservés, en lecture seule | Supprimés |
| Fichiers, branches et worktrees | Restent sur le disque | Restent sur le disque |
| Retour en arrière | **Unarchive** | Aucun |

{{< callout type="warning" >}}
Vous ne pouvez pas annuler la suppression d’un espace de travail.
{{< /callout >}}

1. Ouvrez le menu **`⋯`** de l’espace de travail.
2. Choisissez **Archive** ou **Delete**.
3. Confirmez dans la boîte de dialogue.

Vous pouvez aussi faire glisser l’espace de travail sur la section **Archived**. La même boîte de dialogue s’ouvre alors.

Si une machine est hors ligne à ce moment, ses agents et ses terminaux s’arrêtent lorsqu’elle se connecte de nouveau.

Un espace de travail archivé est déplacé dans la section **Archived**. Vous pouvez lire l’historique de ses discussions, mais vous ne pouvez pas envoyer de message, ouvrir d’onglet ni changer de branche.

Pour poursuivre le travail, choisissez **Unarchive** dans le menu de l’espace de travail. LeapMux redémarre les agents de l’espace de travail et reprend le traitement de leurs files d’attente. Le tour que l’archivage a arrêté ne se poursuit pas : demandez donc à l’agent de continuer. Pour démarrer un nouveau shell dans un terminal, appuyez sur `Enter` dans celui-ci.

Le menu **`⋯`** à côté de **Archived** contient deux autres commandes. **Unarchive All** rétablit tous les espaces de travail archivés. **Empty Archive…** supprime tous les espaces de travail archivés.

Un espace de travail supprimé laisse ses worktrees sur le disque. Pour les supprimer, consultez la section [Nettoyer les anciens worktrees](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees). Pour connaître les autres événements qui arrêtent un agent, consultez la page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/).

## Utiliser un espace de travail sur plusieurs appareils {#use-a-workspace-on-several-devices}

Vous voyez les mêmes espaces de travail dans chaque navigateur et chaque application LeapMux Desktop connectés au même Hub avec votre compte. Une modification faite sur un appareil apparaît immédiatement sur les autres. Si deux appareils modifient le même élément au même moment, la modification la plus récente est conservée.

| Identique sur tous les appareils | Propre à chaque appareil |
| --- | --- |
| Les espaces de travail, leurs titres, leur ordre et leurs épingles | L’espace de travail, la tuile et l’onglet que vous consultez |
| Les onglets et leurs titres | Le texte que vous avez écrit sans l’envoyer |
| Les tuiles, leurs tailles et les fenêtres flottantes | Les [brouillons](/docs/workspace/open-a-tab/#drafts) et la liste des onglets fermés |
| Les agents, les terminaux et leur sortie | L’ordre de tri, les filtres et les groupes repliés de la barre latérale |

Pour ouvrir les espaces de travail de votre ordinateur sur un téléphone ou sur un autre ordinateur, consultez la page [Utiliser un téléphone ou un autre ordinateur](/docs/machines/phone-and-other-devices/).

LeapMux n’émet le son de fin de tour que dans la fenêtre que vous avez utilisée en dernier. Chaque onglet du navigateur web et chaque fenêtre de l’application de bureau compte comme une fenêtre, quel que soit l’espace de travail affiché. Pour qu’un appareil reste silencieux, effectuez les étapes suivantes sur cet appareil :

1. Ouvrez **Preferences → Notifications**.
2. Cliquez sur **Account default** à côté de **Turn-end sound**, et choisissez **Override on This Device**. Sans cette étape, votre prochain choix s’applique à tous vos appareils.
3. Choisissez **None**.

## En cas de problème {#if-something-goes-wrong}

### LeapMux n’a pas confirmé le nouvel espace de travail {#leapmux-did-not-confirm-the-new-workspace}

La connexion au Hub peut échouer pendant que LeapMux crée un espace de travail. L’espace de travail peut exister même si la boîte de dialogue affiche une erreur. Cliquez sur **Retry Same Creation**. LeapMux envoie de nouveau la même requête : vous n’obtenez donc pas un second espace de travail.

Si l’espace de travail s’ouvre sans disposition, cliquez sur **Retry Load**.

### Un emplacement épinglé affiche un avertissement {#a-pinned-location-shows-a-warning}

Placez le pointeur sur la ligne pour voir le chemin enregistré et la raison. Utilisez ensuite le menu de la ligne.

| Libellé | Signification | Que faire |
| --- | --- | --- |
| **Missing** | Le dossier ne se trouve pas au chemin enregistré. | Remettez le dossier en place, et choisissez **Retry**. |
| **Inaccessible** | LeapMux ne peut pas lire le dossier. | Corrigez les autorisations, et choisissez **Retry**. |
| **Replaced** | Le chemin désigne un autre dossier ou un autre dépôt. | Ouvrez-y un onglet, épinglez la nouvelle ligne et désépinglez l’ancienne. |

Lorsque le Worker est hors ligne, **Offline** s’affiche à droite de la ligne du dossier ou du checkout épinglé. Vous pouvez toujours désépingler le dossier ou le checkout. Lorsque le Worker se reconnecte, vous pouvez de nouveau y ouvrir un onglet.

Si un espace de travail affiche le bouton **Retry Pin Change**, le Hub n’a pas confirmé la dernière épingle que vous avez ajoutée ou retirée. Cliquez sur le bouton pour renvoyer cette modification.

### Un second appareil n’affiche pas une modification {#a-second-device-does-not-show-a-change}

1. Vérifiez que les deux appareils utilisent le même Hub et le même compte.
2. Vérifiez que les deux appareils affichent le même espace de travail.
3. Rechargez la page, ou redémarrez LeapMux Desktop, sur l’appareil qui affiche l’ancien état.

## Pages associées {#related}

- [Onglets](/docs/workspace/tabs/) : fermez, rouvrez et déplacez les onglets d’un espace de travail.
- [Worktrees et branches](/docs/workspace/worktrees-and-branches/) : attribuez à chaque agent sa propre copie du dépôt.
- [Commandes des espaces de travail et des onglets](/docs/reference/commands/workspaces-and-tabs/) : créez, archivez et exportez des espaces de travail depuis un script.
