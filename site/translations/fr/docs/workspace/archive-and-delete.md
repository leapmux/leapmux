---
title: "Archiver ou supprimer un espace de travail"
description: "Archivez un espace de travail pour garder ses discussions, ou supprimez-le. Découvrez ce qui reste sur le disque, le sort de sa mémoire et comment le rétablir."
type: docs
weight: 7
source_blob: 049b2ed21e8db546a38b0854c3cdff8d70a651c0
---

Une fois le travail terminé, archivez ou supprimez son espace de travail. Cette page compare l’archivage et la suppression, et indique ce que chaque option conserve.

## Archiver ou supprimer {#archive-or-delete}

Archivez un espace de travail lorsque vous souhaitez conserver l’historique de ses discussions. Supprimez l’espace de travail lorsque vous n’avez pas besoin de cet historique.

| | **Archive** | **Delete** |
| --- | --- | --- |
| Agents et terminaux en cours d’exécution | S’arrêtent | S’arrêtent |
| Onglets, historique des discussions et disposition | Conservés, en lecture seule | Supprimés |
| [Discussions parallèles](/docs/agents/side-chats/#find-a-side-chat-again) | Conservées | Conservées pendant 30 jours après leur dernière question. Supprimez-les sous **All** dans l’onglet **Side Chats**. |
| Entrées dans la [mémoire partagée](/docs/workspace/shared-memory/) | Conservées, mais aucun agent ne les reçoit | Selon votre choix |
| Fichiers, branches et worktrees | Restent sur le disque | Restent sur le disque, sauf un dossier Scratch que vous choisissez de supprimer |
| Retour en arrière | **Unarchive** | Aucun |

{{< callout type="warning" >}}
Vous ne pouvez pas annuler la suppression d’un espace de travail.
{{< /callout >}}

1. Ouvrez le menu **`⋯`** de l’espace de travail.
2. Choisissez **Archive** ou **Delete**.
3. Confirmez dans la boîte de dialogue.

Vous pouvez aussi faire glisser l’espace de travail sur la section **Archived**. La même boîte de dialogue s’ouvre alors.

Si une machine est hors ligne à ce moment, ses agents et ses terminaux s’arrêtent lorsqu’elle se connecte de nouveau.

## Reprendre un espace de travail archivé {#continue-an-archived-workspace}

Un espace de travail archivé est déplacé dans la section **Archived**. Vous pouvez lire l’historique de ses discussions, mais vous ne pouvez pas envoyer de message, ouvrir d’onglet ni changer de branche.

Pour poursuivre le travail, choisissez **Unarchive** dans le menu de l’espace de travail. LeapMux redémarre les agents de l’espace de travail et reprend le traitement de leurs files d’attente, sauf pour les agents d’[exécutions d’automatisation](/docs/automations/runs/) terminées, qui restent arrêtés. Pour l’espace de travail d’une automatisation, le désarchivage lève uniquement la pause provoquée par l’archivage ; toute autre pause reste active. Le tour que l’archivage a arrêté ne se poursuit pas : demandez donc à l’agent de continuer. Pour démarrer un nouveau shell dans un terminal, appuyez sur `Enter` dans celui-ci.

Le menu **`⋯`** à côté de **Archived** contient deux autres commandes. **Unarchive All** rétablit tous les espaces de travail archivés. **Empty Archive…** supprime tous les espaces de travail archivés, supprime toute automatisation appartenant à un espace de travail archivé et déplace leurs entrées de la mémoire partagée sous **Deleted**. La suppression d’un seul espace de travail d’automatisation supprime aussi son automatisation et arrête son calendrier et ses vérifications.

## Choisir ce qui disparaît avec l’espace de travail {#decide-what-a-deletion-takes-with-it}

Si l’espace de travail contient les éléments suivants, la boîte de dialogue de suppression vous demande quoi en faire :

- **Ses entrées dans la mémoire partagée.** Déplacez-les vers un dépôt de l’espace de travail, ou supprimez-les. Les entrées supprimées restent sous **Deleted** dans la mémoire pendant {{< duration account-store-retention >}}. Les instructions de l’espace de travail disparaissent avec lui.
- **Son [dossier Scratch](/docs/agents/start-an-agent/#work-without-a-project).** Une case à cocher permet de supprimer aussi le dossier. Tous les fichiers du dossier sont alors supprimés, et vous ne pouvez pas annuler cette suppression. La suppression arrête aussi toutes les [discussions parallèles](/docs/agents/side-chats/) de ce dossier qui sont encore en train de répondre. La case à cocher n’apparaît pas lorsque la machine est hors ligne.

Un espace de travail supprimé laisse ses worktrees sur le disque. Pour les supprimer, consultez la section [Nettoyer les anciens worktrees](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees).

## Utiliser la ligne de commande {#use-the-command-line}

```sh
leapmux workspace archive <workspace>
leapmux workspace unarchive <workspace>
leapmux workspace delete <workspace>
```

`leapmux workspace delete` supprime aussi les entrées de l’espace de travail. Pour en conserver certaines, déplacez-les d’abord avec `leapmux memory move <entry> --to repository`.

## Pages associées {#related}

- [Espaces de travail](/docs/workspace/workspaces/) : créez un espace de travail, et retrouvez-le dans la barre latérale.
- [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) : les autres événements qui arrêtent un agent.
- [Fermer et supprimer des worktrees](/docs/workspace/close-and-delete-worktrees/) : supprimez les fichiers d’anciens travaux.
