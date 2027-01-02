---
title: "Fermer et supprimer des worktrees"
description: "Décidez du sort du travail à la fermeture du dernier onglet d’un worktree Git, supprimez un worktree sans perdre de commits et nettoyez les anciens worktrees."
type: docs
weight: 7
source_blob: 81431f5cca5adf4ce63f7e7f82e0adbf4ec0aa90
---

Cette page montre ce que vous pouvez perdre lorsque vous fermez ou supprimez un [worktree](/docs/workspace/worktrees-and-branches/), et comment trouver et supprimer ceux dont vous n’avez plus besoin.

## Fermer le dernier onglet d’un checkout {#close-the-last-tab-of-a-checkout}

LeapMux vous demande que faire du travail lorsque vous fermez le dernier onglet d’un worktree. Il ouvre la boîte de dialogue **Close Last Tab**.

{{< screenshot src="close-last-tab-dialog" alt="Boîte de dialogue Close Last Tab d’un worktree avec des modifications non validées, la case à cocher d’une suppression forcée, la case Pin checkout in this workspace, et les boutons Cancel, Commit and Push, Force Delete Worktree et Close Anyway" caption="Avant la fermeture de l’onglet, la boîte de dialogue montre ce que vous pouvez perdre." >}}

Pour le checkout principal, la boîte de dialogue ne s’ouvre que lorsque vous fermez le dernier onglet d’une branche et que l’une des conditions suivantes est remplie :

- Le checkout contient des modifications non validées.
- La branche contient des commits qui ne sont pas poussés.
- La branche amont n’existe plus.
- LeapMux n’a pas pu vérifier tous les fichiers, par exemple dans un sparse checkout.

| Bouton | Effet |
| --- | --- |
| **Cancel** | Laisse l’onglet ouvert. |
| **Commit and Push** ou **Push** | Enregistre le travail sur `origin`. La boîte de dialogue reste ouverte. |
| **Close Anyway** | Ferme l’onglet. Les fichiers et la branche restent sur le disque. |
| **Delete Worktree** ou **Force Delete Worktree** | Ferme l’onglet et supprime le dossier ainsi que sa branche. La [section suivante](#delete-a-worktree) indique ce que vous perdez. |

**Close Anyway** et le bouton de suppression nécessitent un second clic de confirmation. Cochez **Pin checkout in this workspace** pour conserver la ligne dans la barre latérale après la fermeture de l’onglet.

Lorsque vous fermez un onglet qui a des onglets enfants, la boîte de dialogue **Close Tabs** répertorie chaque worktree qui perd son dernier onglet. Elle conserve tous les worktrees, sauf ceux pour lesquels vous choisissez **Delete Worktree** ou **Force Delete**.

L’onglet se ferme sans la boîte de dialogue **Close Last Tab** dans les cas suivants. Les fichiers et la branche restent sur le disque :

- La machine est hors ligne.
- L’onglet a démarré dans un sous-dossier du checkout, et non dans son dossier racine.
- Le checkout principal ne contient aucune modification non validée, et LeapMux ne peut pas compter les commits non poussés, car le dépôt ne contient aucune branche récupérée depuis `origin`.

## Supprimer un worktree {#delete-a-worktree}

{{< callout type="warning" >}}
La suppression efface aussi les fichiers ignorés par Git, comme `.env`, et LeapMux ne vous en avertit pas.
{{< /callout >}}

1. Ouvrez le menu **`⋯`** du worktree dans la barre latérale gauche, et choisissez **Delete Worktree…**.
2. Lisez ce qu’affiche la boîte de dialogue : les modifications non validées, les commits que vous pouvez perdre et les onglets qui se ferment.
3. Cliquez sur **Delete Worktree**, puis cliquez de nouveau dessus pour confirmer.

LeapMux ferme les onglets du worktree, arrête toutes les [discussions parallèles](/docs/agents/side-chats/) de ce worktree qui sont encore en train de répondre, puis supprime le dossier et sa branche.

### Quand vous pouvez perdre du travail {#when-you-can-lose-work}

Lorsque la suppression peut entraîner une perte de travail, la boîte de dialogue en indique les raisons, et vous ne pouvez supprimer le worktree qu’après avoir coché une case. Cela se produit dans les cas suivants :

- Le worktree contient des modifications non validées.
- La branche contient des commits que ne contient aucune autre branche locale, aucun tag ni aucune branche de suivi à distance. Un « squash merge » crée un nouveau commit : il ne préserve donc pas les commits de la branche.
- Le worktree contient un sous-module ou un autre dépôt Git.
- LeapMux n’a pas pu vérifier tous les fichiers, ou n’a pas pu vérifier les commits.

{{< screenshot src="delete-branch-dialog" alt="Boîte de dialogue Delete Worktree avec des modifications non validées, un avertissement indiquant qu’une suppression forcée est nécessaire, une case à cocher pour la confirmer, et les boutons Cancel, « Commit and Push », « Close Tabs, Keep Worktree » et « Force Delete Worktree »" caption="LeapMux ne supprime le travail qu’une fois la case cochée." >}}

Choisissez l’une des options suivantes :

- **Commit and Push** ou **Push** enregistre le travail sur `origin`. Vous pouvez ensuite supprimer le worktree sans forcer la suppression.
- **Close Tabs, Keep Worktree** ferme les onglets et conserve le dossier.
- **Force Delete Worktree** supprime le dossier avec tout son contenu, ainsi que la branche. Avant de cliquer dessus, cochez la case qui indique ce que vous perdez. Vous ne pouvez pas récupérer une modification que vous n’avez pas validée.

### Récupérer une branche supprimée {#get-a-deleted-branch-back}

Après une suppression, un message affiche l’ID du dernier commit de la branche. Cet ID vous permet de restaurer la branche et ses commits :

1. Cliquez sur **Copy Commit ID** dans le message avant qu’il ne se ferme.
2. Exécutez `git branch <branch> <commit-id>` dans le dépôt.

Cette procédure fonctionne jusqu’à ce que Git supprime les commits, un certain temps après la suppression.

## Nettoyer les anciens worktrees {#clean-up-old-worktrees}

LeapMux ne supprime pas de lui-même les anciens worktrees de vos propres onglets. Un worktree reste sur le disque après la fermeture de ses onglets avec **Close Anyway**, et après la suppression de son espace de travail. La barre latérale n’affiche que les worktrees qui ont un onglet ou qui sont épinglés. Pour les [exécutions d’automatisation](/docs/automations/runs/#cleanup-of-old-runs), le nettoyage automatique conserve tout worktree contenant des fichiers modifiés ou nouveaux ou des commits uniques, et supprime les worktrees propres ainsi que les fichiers ignorés par Git, y compris les plans et les registres dans `.leapmux`.

Pour supprimer un ancien worktree dans l’application :

1. Cliquez sur **New Terminal**, et choisissez le dossier du dépôt.
2. Cliquez sur le bouton qui affiche la branche et le mode Git, et choisissez **Use Existing Worktree**.
3. Choisissez le worktree dans la liste, et cliquez sur **Open Terminal**.
4. Fermez l’onglet, cliquez sur **Delete Worktree** dans la boîte de dialogue, puis cliquez de nouveau dessus pour confirmer. Si le bouton indique **Force Delete Worktree**, [vous pouvez perdre du travail](#when-you-can-lose-work).

Pour vérifier et supprimer plusieurs worktrees, utilisez les commandes. Ouvrez un onglet de terminal dans le dépôt, et affichez la liste de ses worktrees :

```sh
leapmux worktree list
```

Vérifiez ensuite un worktree, puis supprimez-le. Remplacez le chemin d’exemple par un chemin de la liste :

```sh
leapmux worktree inspect ~/code/shop-worktrees/fix-login
leapmux worktree remove ~/code/shop-worktrees/fix-login
```

`inspect` affiche les modifications non validées, les commits qui ne sont pas poussés et les commits que la suppression fait perdre. `remove` supprime le dossier et sa branche. La commande refuse de s’exécuter, sans rien modifier, dans les cas suivants :

- Un onglet utilise le worktree. Un onglet d’un espace de travail archivé compte aussi.
- Le worktree contient des modifications non validées.
- La branche contient des commits que ne contient aucune autre branche locale, aucun tag ni aucune branche de suivi à distance. Un « squash merge » crée un nouveau commit : il ne préserve donc pas les commits de la branche.

Ajoutez `--keep-branch` pour ne supprimer que le dossier. Ajoutez `--force` pour supprimer le worktree et sa branche, avec tout le travail qu’ils contiennent. `remove` affiche l’ID du commit sur lequel se trouvait la branche, ainsi que la commande qui restaure la branche. Cette procédure fonctionne jusqu’à ce que Git supprime les commits, un certain temps après la suppression. Consultez [`leapmux worktree remove`](/docs/reference/commands/git-and-files/#leapmux-worktree-remove).

## En cas de problème {#if-something-goes-wrong}

### LeapMux ne peut pas supprimer le worktree {#leapmux-cannot-delete-the-worktree}

La boîte de dialogue affiche la raison. Une suppression forcée ne résout pas les cas suivants :

| Raison | Que faire |
| --- | --- |
| Un onglet que la suppression fermerait est épinglé. | [Désépinglez d’abord l’onglet](/docs/workspace/tabs/#pin-a-tab). |
| Le worktree est verrouillé. | Exécutez `git worktree unlock <path>`. |
| Il contient un autre worktree. | Supprimez d’abord le worktree imbriqué. |
| Un agent l’utilise comme dossier supplémentaire. | Fermez cet agent. |
| Il n’a pas de branche (HEAD détachée). | Choisissez d’abord **Switch to Branch…**. |
| LeapMux ne le suit pas. | Ouvrez un terminal dans son dossier racine, et réessayez. |

### Le worktree existe toujours après la suppression {#the-worktree-is-still-there-after-the-deletion}

LeapMux vérifie de nouveau le worktree après la fermeture des onglets. Si un agent a créé un commit ou modifié un fichier entre-temps, LeapMux conserve le worktree et affiche la raison. LeapMux conserve aussi le worktree lorsqu’une discussion parallèle dans le dossier ne s’arrête pas dans un délai de 10 secondes. Suivez la procédure de la section [Nettoyer les anciens worktrees](#clean-up-old-worktrees).

Si trop de demandes d’approbation sont en attente, le Worker peut refuser un nouvel examen. Terminez un examen en cours ou laissez-le expirer. Demandez ensuite un nouvel examen.

Laissez intacts les fichiers du répertoire d’administration Git du worktree lié. Le Worker utilise `leapmux/worktree-id` pour reconnaître le worktree que vous avez sélectionné. Chaque fichier `leapmux/removal-<digest>-<suffix>` identifie une suppression. Le Worker peut préparer une suppression sans enregistrer le worktree pour un onglet.

Si le Worker reprend une annulation interrompue alors que le worktree n’existe plus, il conserve la branche si elle existe encore. Examinez la branche avant de décider de la supprimer ou de la conserver.

### La connexion a échoué pendant un push ou une suppression {#the-connection-failed-during-a-push-or-a-deletion}

LeapMux ne peut pas savoir si Git a terminé l’opération. Vérifiez la branche distante ou le dossier avant de réessayer.

## Pages associées {#related}

- [Worktrees et branches](/docs/workspace/worktrees-and-branches/) : créez un worktree, puis validez et poussez le travail.
- [Archiver ou supprimer un espace de travail](/docs/workspace/archive-and-delete/) : ce qu’un espace de travail laisse sur le disque.
- [Commandes Git et de fichiers](/docs/reference/commands/git-and-files/) : inspectez et supprimez des worktrees depuis un script.
