---
title: "Relire une modification et envoyer des commentaires"
description: "Lisez ce qu’un agent a modifié sur une branche, commentez des lignes, envoyez le tout en un message, puis créez un commit, poussez et ouvrez une pull request."
type: docs
weight: 2
source_blob: 9512c5809034fe05c888f48aa9e6c1bc73f7eee9
---

Ce guide montre comment relire le travail d’un agent comme celui d’un collègue : lire le diff, commenter des lignes, vérifier la correction et pousser le résultat.

{{< video-clip src="review-and-fix" alt="Le diff d’une modification s’affiche à côté de la discussion. La personne qui relit fait glisser le pointeur sur les numéros de trois lignes, cite ces lignes dans le composer de l’agent avec une remarque, et l’agent corrige la comparaison pendant que le diff se met à jour en même temps que le fichier." caption="La méthode rapide pour un seul commentaire : citez les lignes dans votre message et regardez le diff se mettre à jour avec la correction." >}}

## Avant de commencer {#before-you-begin}

- Un agent a modifié des fichiers sur une branche d’un dépôt Git et a terminé son tour. Peu importe qu’il ait déjà validé ou non la modification dans un commit.

## Relire la modification dans l’application {#review-the-change-in-the-app}

1. Sélectionnez l’onglet de l’agent. À droite, la section **Files** affiche le dossier de cet agent. Si la barre latérale droite est masquée, appuyez sur `⌥⌘]` / `Ctrl+Alt+]`.
2. Choisissez **Branch**. La liste affiche chaque fichier qui diffère de la branche de base, comme `main`. Elle tient compte des commits de la branche, des modifications non validées et des nouveaux fichiers.
3. Cliquez sur un fichier. Son diff s’ouvre dans un onglet. Pour voir la discussion en même temps, cliquez sur **Split Vertically** dans la barre d’onglets. Faites un clic droit sur l’onglet du fichier, choisissez **Move to Tile**, puis sélectionnez la tuile vide.
4. Faites glisser le pointeur vers le bas sur les numéros des lignes à commenter — y compris sur des lignes supprimées et ajoutées ensemble —, puis cliquez sur **Comment** dans la petite barre d’outils. Écrivez votre commentaire en Markdown dans la carte intégrée, cliquez éventuellement sur **Attach File**, puis cliquez sur **Add Comment**. Par exemple :

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

   Le commentaire est un brouillon. L’agent ne le reçoit pas encore. Vous pouvez aussi sélectionner du texte dans du Markdown mis en forme, un aperçu HTML, un artefact, un message de discussion ou un terminal pour y ajouter un brouillon de commentaire.

   Si vous ne comprenez pas les lignes, cliquez sur **Ask in Side Chat…** au lieu de **Comment**. **Add as Comment**, sous la réponse, commence un commentaire avec le texte de la réponse. Consultez la section [Poser une question dans une discussion parallèle](/docs/agents/chat/#ask-in-a-side-chat).
5. Après avoir lu tout le fichier, cochez **Mark Viewed** au-dessus du diff. La liste indique alors combien de fichiers vous avez vus.
6. Répétez les étapes 3 à 5 pour les autres fichiers.
7. Ouvrez **Drafts** dans la barre de titre ou sous un fichier pour consulter ou modifier vos brouillons, ou y accéder directement depuis n’importe quel onglet, choisissez le destinataire dans le menu **Target Agent**, puis cliquez sur le bouton d’envoi (par exemple **Send 3 Comments**). L’agent reçoit un seul message contenant tous les commentaires, chacun accompagné de son emplacement, de son extrait cité et de ses pièces jointes. Les lots volumineux sont découpés automatiquement en parties ordonnées.
8. Regardez le diff. Il se met à jour en même temps que le fichier : vous voyez donc la correction dès que l’agent l’enregistre.
9. Un fichier qui change après que vous l’avez marqué perd le badge **Viewed** dans la liste. Ouvrez-le de nouveau, puis cliquez sur **Since Last Review** sous le fichier. Le diff n’affiche alors que ce qui a changé depuis que vous avez marqué le fichier.
10. Cliquez sur **New Terminal**, ouvrez le terminal dans le même dossier et lancez la vérification de votre projet, par exemple `npm test`.

Répétez ces étapes jusqu’à ce que la modification vous convienne. Si vous préférez envoyer des lignes dans un message que vous rédigez vous-même, cliquez sur **Quote** au lieu de **Comment**. La page [Fichiers et diffs](/docs/workspace/files-and-diffs/#send-lines-to-an-agent) explique cette méthode.

Lorsqu’au moins trois espaces de travail attendent votre relecture, la barre latérale gauche affiche une note, par exemple **127 unreviewed lines in 4 workspaces**. Cliquez sur la note pour voir le nombre de lignes à relire dans chaque espace de travail, puis choisissez-en un pour ouvrir dans **Branch** la liste de ses fichiers modifiés. Consultez la section [Voir ce que vous n’avez pas encore relu](/docs/workspace/attention/#see-what-you-did-not-review).

## Choisir la branche de base {#choose-the-base-branch}

LeapMux compare la branche au commit à partir duquel elle diverge de la branche de base. Une modification apportée ensuite à `main` par une autre personne n’apparaît donc pas.

La branche de base est la branche par défaut d’`origin`. Sans dépôt distant, il s’agit de `main` ou de `master`. Pour en choisir une autre, cliquez sur le texte au-dessus de la liste, par exemple **4 changed since main**, puis sélectionnez une branche. LeapMux conserve votre choix pour ce checkout sur cet appareil.

## Créer un commit, pousser et ouvrir une pull request {#commit-push-and-open-a-pull-request}

Demandez-le à l’agent. Il connaît la modification et peut donc rédiger le message de commit :

```text
Commit this change with a short message that says why. Then push the branch.
```

LeapMux n’a pas de commande pour créer une pull request. Demandez à l’agent d’en ouvrir une, ou exécutez l’outil de votre hébergeur Git dans un onglet de terminal. Avec la GitHub CLI, par exemple :

```sh
gh pr create --fill
```

Lorsque vous fermez le dernier onglet d’un worktree, LeapMux vous demande quoi faire du dossier et de la branche. La page [Fermer et supprimer des worktrees](/docs/workspace/close-and-delete-worktrees/) explique chaque choix.

## Depuis la ligne de commande {#from-the-command-line}

Ouvrez un onglet de terminal de LeapMux dans le dossier de l’agent. Affichez la liste des fichiers de la branche et lisez le diff. `--base` sélectionne la branche de base :

```sh
leapmux git review status --base main
leapmux git diff --base main
```

Écrivez un commentaire sur les lignes 12 à 14 d’un fichier, et marquez un autre fichier comme vu. Vos commentaires et vos marquages sont les mêmes dans l’application et en ligne de commande :

```sh
leapmux git review comment create src/login.js:12-14 "Use a comparison in constant time, and add a test."
leapmux git review mark src/session.js
```

Envoyez tous les commentaires. Remplacez `rate-limit` par le titre de votre agent :

```sh
leapmux git review send title:rate-limit
```

Lorsqu’un fichier change après que vous l’avez marqué, cette commande n’affiche que ce qui a changé depuis :

```sh
leapmux git review diff
```

Vérifiez le résultat, validez-le dans un commit et poussez la branche :

```sh
npm test
leapmux git commit --all --message "Compare the token in constant time"
leapmux git push
```

## Étapes suivantes {#next-steps}

- [Demander un deuxième avis](/docs/guides/second-opinion-review/) : faites relire la modification par un autre agent avant de le faire vous-même.
- [Fichiers et diffs](/docs/workspace/files-and-diffs/) : découvrez les modifications indexées, la vue côte à côte et les autres types de fichiers.
- [Commandes Git](/docs/reference/commands/git-and-files/#leapmux-git-review) : consultez toutes les options de `leapmux git review`.
- [Vérifier le travail mené en parallèle avant de fusionner](/docs/guides/verify-parallel-work/) : vérifiez les modifications combinées de plusieurs agents.
