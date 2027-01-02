---
title: "Groupes d’artefacts"
description: "Conservez les captures d’écran, rapports et tableaux liés d’un agent dans un même groupe. Parcourez sa galerie, téléchargez-le en ZIP et publiez un dossier."
type: docs
weight: 12
source_blob: 99d975eff6b2a136fa9cd80ab0607f4a832ca4f3
---

Un **groupe d’artefacts** est un dossier d’[artefacts](/docs/workspace/artifacts/) liés, comme les captures d’écran et le rapport d’une exécution de tests. Il peut contenir des sous-groupes, et chacun de ses artefacts conserve ses propres versions.

## Obtenir un groupe d’un agent {#get-a-group-from-an-agent}

1. Demandez plusieurs résultats liés, par exemple :

   ```text
   Take screenshots of each checkout step on a desktop and on a phone, and publish them as one artifact group.
   ```

2. Une seule carte pour l’ensemble du groupe apparaît dans la discussion, avec des miniatures de ses premières images. Cliquez sur une miniature pour afficher un aperçu de l’image par-dessus la discussion. Pour afficher un aperçu d’un autre fichier, cliquez sur **View Contents**, puis sur le nom du fichier. Pour afficher la galerie, cliquez sur **Open in Tab** sur la carte.

Dans l’aperçu, cliquez sur **Previous Item** ou **Next Item**, ou appuyez sur `[` ou `]`. Vous parcourez ainsi tous les artefacts du groupe, y compris ceux des sous-groupes. Appuyez sur `Esc` pour revenir à la discussion.

Lorsque l’agent modifie un fichier et publie de nouveau le dossier, le fichier reçoit une nouvelle version, tandis que le groupe reste le même. Un onglet ouvert affiche la modification sans rechargement.

## Parcourir un groupe {#look-through-a-group}

L’onglet d’un groupe s’ouvre sur sa galerie. Une liste à gauche affiche ses sous-groupes et ses artefacts. Dans une tuile étroite, la liste s’affiche au-dessus de la galerie. Sur un téléphone, un menu en haut remplace la liste.

- **Choisir ce que vous voyez :** **This Folder** affiche les sous-groupes et les artefacts d’un seul dossier. **All Items** affiche les artefacts de tous les sous-groupes ensemble. Les boutons sous le titre n’affichent qu’un seul type, comme les images. **List** affiche des lignes au lieu de miniatures.
- **Ouvrir un artefact :** cliquez sur sa carte. L’onglet affiche alors l’artefact avec ses versions, comme le fait un [onglet dédié](/docs/workspace/artifacts/#read-and-compare). **Open in Tab** ouvre un onglet de ce type.
- **Passer au suivant :** cliquez sur **Previous Item** ou **Next Item**, ou appuyez sur `[` ou `]`. Vous parcourez les artefacts qu’affichait la galerie : choisissez donc d’abord d’afficher les images pour ne voir qu’elles. `Esc` permet de revenir à la galerie.
- **Ouvrir un sous-groupe :** cliquez dessus dans la galerie ou dans la liste. **Open Group in Tab** l’ouvre dans son propre onglet.

Le chemin affiché au-dessus d’un artefact ou d’un sous-groupe commence par **Gallery**. Cliquez dessus pour revenir à la racine du groupe. Si les noms des dossiers ne tiennent pas dans le chemin, ouvrez **Parent Folders** (⋯) et choisissez un dossier.

## Conserver un groupe, le masquer et créer un lien {#keep-link-and-hide-a-group}

- **Conserver une copie :** cliquez sur **Download Archive** dans la galerie. Le fichier ZIP contient la version la plus récente de chaque artefact, dans les dossiers du groupe.
- **Créer un lien vers le groupe :** cliquez sur **Copy Group Link**. Le lien ne s’ouvre qu’avec votre propre compte.
- **Le retrouver :** la section **Artifacts** et **Artifacts Library** affichent un groupe sur une seule ligne. Dans la bibliothèque, cliquez sur la flèche de la ligne pour en afficher le contenu. Une recherche trouve également un fichier situé dans un groupe.
- **Le masquer :** sélectionnez la ligne dans la bibliothèque et cliquez sur **Hide**. Cela masque tout le contenu du groupe. Les liens dans la discussion continuent de fonctionner.

## Publier un dossier depuis une commande {#publish-a-folder-from-a-command}

Un agent utilise ces commandes pendant son tour, et vous pouvez les utiliser dans un onglet de terminal.

1. Publiez un dossier. Remplacez `<folder>` par son chemin. Chaque dossier qu’il contient devient un sous-groupe.

   ```sh
   leapmux artifact group publish <folder> --title "Test run" --json
   ```

   La réponse contient l’identifiant `groupId`.

2. Après avoir modifié des fichiers, publiez de nouveau le même dossier. Remplacez `<group>` par l’identifiant `groupId`.

   ```sh
   leapmux artifact group revise <group> <folder> --json
   ```

   Chaque fichier modifié reçoit une nouvelle version. Un nouveau fichier devient un nouvel artefact dans le groupe.

3. Vérifiez le résultat :

   ```sh
   leapmux artifact group get <group> --json
   ```

Ces options sont utiles dans un script :

- **Exclure des fichiers :** transmettez `--exclude "*.log"`. LeapMux exclut toujours `.git`.
- **Regrouper des artefacts publiés un par un :** transmettez `--artifact <artifact>` pour chaque artefact, avec ou sans dossier. Chacun rejoint le groupe avec toutes ses versions. L’artefact conserve son nom de fichier, ou utilise son titre s’il n’a pas de nom de fichier. Lorsque le groupe contient déjà ce nom, LeapMux ajoute un numéro, comme dans `screenshot-2.png`.
- **Fichiers supprimés :** un artefact reste dans le groupe lorsque son fichier n’est plus dans le dossier. Transmettez `--prune` pour le retirer du groupe.
- **Un seul fichier :** `leapmux artifact publish <file> --group <group>` ajoute un artefact au groupe.
- **Sans carte dans la discussion :** transmettez `--no-card`.
- **Fichier ZIP :** `leapmux artifact group get <group> --output <file>` télécharge le groupe.

Vous pouvez [consulter un groupe sur un autre Worker](/docs/workspace/artifacts/#read-from-another-worker) et modifier son titre ou son résumé avec `leapmux artifact group revise <group> --worker <worker> --title "Final results"`. Publiez les fichiers depuis un onglet du Worker qui héberge le groupe.

La [référence des commandes d’artefact](/docs/reference/commands/artifacts/) répertorie toutes les options, ainsi que le format du manifeste permettant d’attribuer un titre propre à chaque fichier.

## Pages associées {#related}

- [Artefacts](/docs/workspace/artifacts/#limits) : versions, citations, exportations et toutes les limites.
- [Résoudre les problèmes d’artefacts](/docs/troubleshooting/artifacts/) : un groupe trop volumineux et une version que LeapMux refuse.
