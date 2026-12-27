---
title: "Résoudre les problèmes d’artefacts"
description: "Que faire si un agent ne peut pas publier d’artefact, si un tableau affiche une erreur, ou si un aperçu HTML ou un lien vers une version ne fonctionne pas."
type: docs
weight: 6
source_blob: ac2ed5cde7f874aa7de5f2f989941f2779d950a5
---

Chaque titre correspond à un problème que vous rencontrez. Pour une utilisation normale, consultez les pages [Artefacts](/docs/workspace/artifacts/) et [Groupes d’artefacts](/docs/workspace/artifact-groups/).

## Un agent ou un terminal ne peut pas publier d’artefact {#an-agent-or-a-terminal-cannot-publish-an-artifact}

`leapmux artifact publish` ou `leapmux artifact revise` échoue.

**Cause :** l’une des conditions suivantes est remplie :

- La commande s’exécute en dehors d’un onglet LeapMux, ou dans le terminal Quake.
- L’agent exécute la commande après la fin de son tour.
- La sandbox de l’agent empêche la commande d’accéder à LeapMux.
- Le fichier est vide ou dépasse 10 Mio.
- LeapMux ne peut pas déterminer le type à partir du nom du fichier.

**Solution :**

1. Dans l’onglet où la commande échoue, affichez la variable qui relie une commande à LeapMux :

   ```sh
   echo "$LEAPMUX_CONTROL_SOCK"
   ```

   Une ligne vide signifie que la commande ne s’exécute pas dans un onglet LeapMux. Exécutez-la depuis un onglet d’agent ou un onglet de terminal.

2. Si le tour de l’agent est terminé, envoyez un message qui demande à l’agent de publier le fichier.
3. Si l’agent n’a pas l’autorisation d’utiliser le socket, autorisez la commande dans sa demande d’approbation. Vous pouvez aussi modifier les paramètres de la sandbox de l’agent.
4. Si le message demande `--kind`, ajoutez le type, par exemple `--kind markdown`. `leapmux artifact publish --help` répertorie tous les types.

## Un groupe d’artefacts est trop volumineux pour être publié {#an-artifact-group-is-too-large-to-publish}

`leapmux artifact group publish` ou `leapmux artifact group revise` échoue, et le message indique une limite.

**Cause :** l’une des conditions suivantes est remplie :

- Le groupe contient plus de 200 artefacts, plus de 64 sous-groupes ou plus de 8 niveaux de dossiers.
- Une même commande publie plus de 50 Mio, ou l’ensemble du groupe dépasse 100 Mio.
- Un fichier est vide ou dépasse 10 Mio.

**Solution :**

1. Excluez les fichiers dont vous n’avez pas besoin, par exemple avec `--exclude "*.log"`.
2. Pour la limite par commande, publiez d’abord une partie des fichiers. Ajoutez les autres avec `leapmux artifact group revise <group> <folder>`.
3. Si le groupe reste trop volumineux, publiez plusieurs groupes.

## Une nouvelle version est refusée parce que la source n’est pas disponible {#a-new-version-is-refused-because-the-source-is-unavailable}

`leapmux artifact revise` échoue avec le message **artifact source or revision is unavailable** (la source ou la version de l’artefact n’est pas disponible).

**Cause :** l’espace de travail de l’onglet qui a publié cette version est archivé. Une commande exécutée dans un autre onglet ne peut pas utiliser cette version, avec ou sans `--fork`. LeapMux peut aussi avoir supprimé l’artefact.

**Solution :** désarchivez l’espace de travail et exécutez de nouveau la commande. Vous pouvez aussi publier le fichier comme nouvel artefact avec `leapmux artifact publish`.

## Un tableau affiche une erreur au lieu des lignes {#a-table-shows-an-error-instead-of-rows}

Un artefact CSV ou TSV affiche une erreur avec un numéro d’enregistrement (record) et un numéro de champ (field).

**Cause :** le tableau enfreint l’une de ces règles :

- La première ligne est un en-tête.
- Chaque ligne comporte autant de champs que l’en-tête.
- Un champ qui contient un séparateur, un guillemet ou un saut de ligne est placé entre guillemets.
- Le tableau comporte au maximum 2 000 lignes, 128 colonnes et 20 000 cellules.

**Solution :** corrigez la ligne indiquée dans le message, puis publiez de nouveau le fichier. Pour voir le fichier exact, cliquez sur **Download Original**.

## Un lien vers une version ne s’ouvre pas {#a-revision-link-does-not-open}

LeapMux affiche **Cannot open the artifact link** (impossible d’ouvrir le lien vers l’artefact).

**Cause :** l’une des conditions suivantes est remplie :

- Vous n’êtes pas connecté au compte qui a créé le lien.
- La machine qui contient l’artefact est hors ligne.
- LeapMux a supprimé l’artefact.

**Solution :**

1. Connectez-vous avec le compte qui a créé le lien. Un lien ne fonctionne pas avec un autre compte.
2. Regardez la section **Workers** de la barre latérale gauche, qui répertorie vos machines. Si la machine est hors ligne, démarrez-y LeapMux.
3. Cliquez sur **Retry**.

Si le lien ne s’ouvre toujours pas, recherchez le titre dans la section **Artifacts**. LeapMux peut supprimer un artefact que rien n’utilise : consultez la section [Masquer et supprimer](/docs/workspace/artifacts/#hide-and-delete).

## Le bouton Message ne trouve pas le message {#the-message-button-does-not-find-the-message}

Vous cliquez sur **Message** dans un onglet d’artefact, et l’onglet affiche **The source message is unavailable. The saved version is still here.** (le message source n’est pas disponible, mais la version enregistrée est toujours là). Il se peut aussi que le bouton soit absent.

**Cause :** le message qui a publié l’artefact n’existe plus. Un artefact que vous avez enregistré à partir d’un fichier, ou qu’un terminal a publié, n’a jamais eu de message.

**Solution :** rien n’est perdu. Vous pouvez lire, citer et télécharger l’artefact.

## Un aperçu HTML reste statique ou ne s’exécute pas {#an-html-preview-stays-static-or-does-not-run}

Le bouton **Run Preview** est absent, ou l’aperçu s’arrête et affiche un message.

**Cause :** la page ne contient aucun script, ou elle utilise un élément que l’aperçu isolé ne prend pas en charge. C’est par exemple le cas d’un canvas, d’un fichier externe ou d’un document très volumineux.

**Solution :** lisez le message situé au-dessus de l’aperçu. Cliquez ensuite sur **Open in Offline Browser Tab** pour voir la page dans un véritable navigateur, sans connexion réseau. Pour corriger la page, ouvrez son code avec **Source**.

## Un PDF ne s’affiche pas {#a-pdf-does-not-show}

**Cause :** le PDF est protégé par un mot de passe. LeapMux ne peut pas afficher un tel fichier.

**Solution :** cliquez sur **Download Original** et ouvrez le fichier sur votre appareil.

## Un téléchargement indique que le fichier Git a changé {#a-download-says-that-the-git-file-changed}

Vous téléchargez la version **HEAD** ou la copie indexée d’un fichier HTML, et LeapMux affiche **The selected Git file changed. Refresh it and try again.** (le fichier Git sélectionné a changé, actualisez-le et réessayez).

**Cause :** quelqu’un a validé ou indexé une nouvelle version pendant que le fichier était ouvert.

**Solution :** cliquez sur **Working**, puis de nouveau sur **HEAD**, et lancez le téléchargement. Pour la copie indexée, exécutez de nouveau `leapmux file open <path> --view-mode staged`.
