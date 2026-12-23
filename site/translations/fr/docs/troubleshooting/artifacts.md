---
title: "Résoudre les problèmes d’artifacts"
description: "Que faire si un agent ne peut pas publier d’artifact, si un tableau affiche une erreur, ou si un aperçu HTML ou un lien vers une version ne fonctionne pas."
type: docs
weight: 6
source_blob: f0360ee7bccca88246c985489707a67dc94c05bb
---

Chaque titre correspond à un problème que vous rencontrez. Pour une utilisation normale, consultez la page [Artifacts](/docs/workspace/artifacts/).

## Un agent ou un terminal ne peut pas publier d’artifact {#an-agent-or-a-terminal-cannot-publish-an-artifact}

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

## Un tableau affiche une erreur au lieu des lignes {#a-table-shows-an-error-instead-of-rows}

Un artifact CSV ou TSV affiche une erreur avec un numéro d’enregistrement (record) et un numéro de champ (field).

**Cause :** le tableau enfreint l’une de ces règles :

- La première ligne est un en-tête.
- Chaque ligne comporte autant de champs que l’en-tête.
- Un champ qui contient un séparateur, un guillemet ou un saut de ligne est placé entre guillemets.
- Le tableau comporte au maximum 2 000 lignes, 128 colonnes et 20 000 cellules.

**Solution :** corrigez la ligne indiquée dans le message, puis publiez de nouveau le fichier. Pour voir le fichier exact, cliquez sur **Download Original**.

## Un lien vers une version ne s’ouvre pas {#a-revision-link-does-not-open}

LeapMux affiche **Cannot open the artifact link** (impossible d’ouvrir le lien vers l’artifact).

**Cause :** l’une des conditions suivantes est remplie :

- Vous n’êtes pas connecté au compte qui a créé le lien.
- La machine qui contient l’artifact est hors ligne.
- LeapMux a supprimé l’artifact.

**Solution :**

1. Connectez-vous avec le compte qui a créé le lien. Un lien ne fonctionne pas avec un autre compte.
2. Regardez la section **Workers** de la barre latérale gauche, qui répertorie vos machines. Si la machine est hors ligne, démarrez-y LeapMux.
3. Cliquez sur **Retry**.

Si le lien ne s’ouvre toujours pas, recherchez le titre dans la section **Artifacts**. LeapMux peut supprimer un artifact que rien n’utilise : consultez la section [Masquer et supprimer](/docs/workspace/artifacts/#hide-and-delete).

## Le bouton Message ne trouve pas le message {#the-message-button-does-not-find-the-message}

Vous cliquez sur **Message** dans un onglet d’artifact, et l’onglet affiche **The source message is unavailable. The saved version is still here.** (le message source n’est pas disponible, mais la version enregistrée est toujours là). Il se peut aussi que le bouton soit absent.

**Cause :** le message qui a publié l’artifact n’existe plus. Un artifact que vous avez enregistré à partir d’un fichier, ou qu’un terminal a publié, n’a jamais eu de message.

**Solution :** rien n’est perdu. Vous pouvez lire, citer et télécharger l’artifact.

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
