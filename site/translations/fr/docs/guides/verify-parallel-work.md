---
title: "Vérifier le travail mené en parallèle avant de fusionner"
description: "Testez les modifications combinées de plusieurs branches dans une copie temporaire, ici ou sur une autre machine. Vos branches et worktrees restent inchangés."
type: docs
weight: 5
source_blob: b58a69184afe2197801383e747b6496c17a9bf29
---

Deux branches peuvent chacune réussir leurs tests et échouer une fois réunies. Par exemple, un agent renomme une fonction, et l’autre agent ajoute un nouvel appel à l’ancien nom. Git fusionne les deux modifications sans conflit, et les tests échouent sur `main`.

Ce guide montre comment tester d’abord le résultat combiné. LeapMux fusionne les branches dans une copie séparée et y exécute vos tests. Il ne modifie ni vos branches, ni vos worktrees, ni `main`.

Les exemples utilisent les branches `rate-limit` et `rate-limit-docs` de la page [Exécuter des agents en parallèle](/docs/guides/parallel-agents/).

## Avant de commencer {#before-you-begin}

- Au moins deux worktrees d’un même dépôt. Le travail de chaque branche se trouve dans des commits.
- Une commande qui teste votre projet à partir d’une copie neuve. Les exemples utilisent `npm ci && npm test`.
- Un dépôt sans sous-modules. Cette vérification ne les prend pas en charge.

## Demander à un agent {#ask-an-agent}

L’application n’a pas de bouton pour cette vérification. Le plus rapide est de la demander à un agent qui travaille dans le dépôt. Modifiez les noms et la commande :

```text
Check whether the branches rate-limit and rate-limit-docs work together on top of main. Use leapmux worktree overlap, preview, and verify, and run "npm ci && npm test" on the combined result. Do not merge anything. Tell me what fails and which branch causes it.
```

Si vous utilisez [`/leapmux-delegate`](/docs/cli/agent-skills/), votre agent effectue lui-même cette vérification avant que vous ne fusionniez.

## Effectuer la vérification vous-même {#check-it-yourself}

Ouvrez un onglet de terminal de LeapMux dans le checkout principal. Les commandes utilisent alors cette machine et ce dépôt.

1. Recherchez les fichiers que les deux branches ont modifiés, ainsi que les conflits de fusion :

   ```sh
   leapmux worktree overlap --base main --check-merge branch:rate-limit branch:rate-limit-docs
   ```

   La commande répertorie les fichiers que les deux branches ont modifiés. La ligne qui contient les deux worktrees commence par `clean` ou par `conflict`. En cas de conflit, demandez à l’un des agents de fusionner l’autre branche dans la sienne, puis recommencez.

2. Combinez les branches et enregistrez le résultat dans un instantané. Un instantané contient les fichiers fusionnés, mais ni branche ni historique. L’ordre des branches est l’ordre de la fusion :

   ```sh
   SNAP=$(leapmux worktree preview --base main branch:rate-limit branch:rate-limit-docs -q)
   ```

   Si un worktree contient des modifications non validées, la commande s’arrête. Demandez à l’agent de les valider dans un commit. Vous pouvez aussi ajouter `--committed` pour les exclure, ou `--working` pour les inclure. `--working` n’inclut un nouveau fichier que si vous ajoutez `--include-untracked <path>`.

3. Exécutez vos tests sur l’instantané :

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --require-current -- sh -c 'npm ci && npm test'
   ```

   LeapMux écrit les fichiers dans un dossier temporaire, y exécute la commande, puis supprime le dossier. La commande affiche `passed` et se termine avec le code 0, ou elle affiche `failed` avec la fin de la sortie des tests et se termine avec le code 1. Avec `--require-current`, elle se termine avec le code 5 si une branche a changé depuis l’étape 2.

Le dossier temporaire ne contient que les fichiers suivis par Git. Il n’a ni `node_modules` ni `.env` : votre commande doit donc créer ce dont elle a besoin. Ce dossier n’est pas une sandbox : la commande s’exécute avec vos droits.

Lorsque les tests réussissent, fusionnez les branches comme d’habitude et exécutez de nouveau les tests sur `main`. C’est important lorsque `main` a reçu de nouveaux commits entre-temps, ou lorsqu’un test lit l’historique Git.

## Effectuer la vérification sur une autre machine {#check-it-on-another-machine}

Procédez ainsi pour tester sous Linux lorsque vous travaillez sur un Mac, ou lorsque votre ordinateur est trop lent. L’autre machine doit être l’un de vos [Workers](/docs/machines/workers/). Elle n’a pas besoin d’une copie du dépôt.

1. Affichez ce que LeapMux enverrait et vérifiez que la machine est prête. Rien n’est encore envoyé à ce stade :

   ```sh
   leapmux worktree status "$SNAP" --files
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --dry-run -- sh -c 'npm ci && npm test'
   ```

   La première commande répertorie chaque fichier. Recherchez les secrets que quelqu’un aurait validés par erreur dans un commit.

2. Envoyez l’instantané à cette machine et exécutez-y les tests :

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --allow-transfer -- sh -c 'npm ci && npm test'
   ```

Répétez `--on` pour utiliser plusieurs machines en même temps. Les tests démarrent lorsque toutes les machines sont prêtes.

`Ctrl+C` n’interrompt que la sortie, et les tests continuent. Au début, la commande affiche l’ID de l’exécution. Utilisez-le pour consulter le résultat plus tard ou pour arrêter les tests :

```sh
leapmux worktree status <run> --follow
leapmux worktree cancel <run>
```

## En cas de problème {#if-something-goes-wrong}

- **Le résultat contient `cleanup unconfirmed` :** LeapMux n’a pas pu vérifier que le programme s’est terminé et que le dossier temporaire a disparu. Examinez cette machine avant d’exécuter de nouveau la commande.
- **La connexion s’interrompt pendant que vous démarrez une exécution :** utilisez `leapmux worktree status <run>`. Si l’état affiché est `unknown`, LeapMux ne peut pas déterminer si les tests ont démarré. Annulez l’exécution et démarrez-en une nouvelle.
- **Le démarrage prend trop de temps :** chaque machine doit être prête en 15 minutes au maximum, transfert compris. Un transfert de 1 Gio sur une connexion avec une latence de 30 ms dépasse déjà ce délai. La taille maximale possible est de 2 Gio.
- **L’instantané a disparu :** LeapMux supprime les instantanés au bout de 24 heures. Créez-en un nouveau.
- **Des fichiers de Git LFS sont absents :** le dossier temporaire ne contient que les petits fichiers pointeurs.

## Étapes suivantes {#next-steps}

- [Relire une modification et envoyer des commentaires](/docs/guides/review-a-change/) : lisez la modification de chaque agent avant de fusionner.
- [Exécuter des agents depuis la CI](/docs/guides/run-in-ci/) : testez chaque push sans saisir de commande.
- [`leapmux worktree verify`](/docs/reference/commands/git-and-files/#leapmux-worktree-verify) : consultez toutes les options et la sortie destinée aux scripts.
