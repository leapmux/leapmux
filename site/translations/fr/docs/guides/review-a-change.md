---
title: "Relire une modification et envoyer des commentaires"
description: "Lisez le diff des modifications d’un agent, renvoyez des lignes avec un commentaire, suivez la correction, créez un commit, poussez et ouvrez une pull request."
type: docs
weight: 2
source_blob: 497e5cbb1a2b6c5c911d25ef0b6b19363ae03e10
---

Ce guide montre comment relire le travail d’un agent comme celui d’un collègue : lire le diff, commenter des lignes, vérifier la correction et pousser le résultat.

{{< video-clip src="review-and-fix" alt="Le diff d’une modification s’affiche à côté de la discussion. La personne qui relit fait glisser le pointeur sur les numéros de trois lignes, cite ces lignes dans le composer de l’agent avec une remarque, et l’agent corrige la comparaison pendant que le diff se met à jour en même temps que le fichier." caption="Faites glisser le pointeur sur les numéros de ligne, citez les lignes avec une remarque et regardez le diff se mettre à jour avec la correction." >}}

## Avant de commencer {#before-you-begin}

- Un agent a modifié des fichiers dans un dépôt Git et a terminé son tour.
- La modification n’est pas encore validée dans un commit. LeapMux compare les fichiers avec le dernier commit : une modification déjà validée n’affiche donc aucun diff. Pour ce cas, consultez la section [L’agent a déjà validé la modification](#the-agent-already-committed).

## Relire la modification dans l’application {#review-the-change-in-the-app}

1. Sélectionnez l’onglet de l’agent. À droite, la section **Files** affiche le dossier de cet agent. Si la barre latérale droite est masquée, appuyez sur `⇧⌘]` / `Ctrl+Shift+]`.
2. Choisissez **Changed**. La liste affiche chaque fichier modifié et chaque nouveau fichier.
3. Cliquez sur un fichier. Son diff s’ouvre dans un onglet. Pour voir la discussion en même temps, cliquez sur **Split Vertically** dans la barre d’onglets, puis faites glisser l’onglet du fichier sur la barre d’onglets de la nouvelle tuile.
4. Faites glisser le pointeur vers le bas sur les numéros des lignes à commenter, puis cliquez sur **Quote**. Le chemin, les numéros de ligne et le code sont insérés dans le composer, c’est-à-dire la zone de saisie de l’agent.
5. Écrivez votre commentaire sous les lignes citées, par exemple :

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

6. Répétez les étapes 3 à 5 pour d’autres lignes. Cliquez ensuite sur **Send**.
7. Regardez le diff. Il se met à jour en même temps que le fichier : vous voyez donc la correction dès que l’agent l’enregistre.
8. Cliquez sur **New Terminal**, ouvrez le terminal dans le même dossier et lancez la vérification de votre projet, par exemple `npm test`.

Répétez ces étapes jusqu’à ce que la modification vous convienne.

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

## L’agent a déjà validé la modification {#the-agent-already-committed}

La liste **Changed** est alors vide. Ouvrez un onglet de terminal dans le dossier de l’agent et comparez la branche avec `main` :

```sh
leapmux git diff --base main
```

La sortie contient aussi les modifications non validées. Envoyez vos commentaires avec le chemin et le numéro de ligne. Pour voir la prochaine modification dans la liste **Changed**, demandez à l’agent de ne pas créer de commit avant votre relecture.

## Depuis la ligne de commande {#from-the-command-line}

Ouvrez un onglet de terminal de LeapMux dans le dossier de l’agent. Lisez le diff et affichez la liste de vos agents :

```sh
leapmux git diff --base main
leapmux agent list
```

Envoyez un commentaire. Remplacez `rate-limit` par le titre de votre agent. `--wait` affiche la réponse lorsque l’agent a terminé :

```sh
leapmux agent send title:rate-limit "In src/login.js, use a comparison in constant time, and add a test." --wait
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
- [Vérifier le travail mené en parallèle avant de fusionner](/docs/guides/verify-parallel-work/) : vérifiez les modifications combinées de plusieurs agents.
