---
title: "Exécuter des agents en parallèle"
description: "Répartissez une tâche entre deux agents, chacun dans son worktree, répondez à leurs questions, relisez et fusionnez les résultats, puis supprimez les worktrees."
type: docs
weight: 1
source_blob: 8ba5ffbf09d83589914692b9dff54338cafb7c75
---

Ce guide montre comment répartir une même tâche entre deux agents qui travaillent en même temps. Chaque agent reçoit son propre worktree Git, c’est-à-dire un dossier séparé avec sa propre branche : aucun des agents n’écrase donc les fichiers de l’autre.

L’exemple ajoute une limitation de débit à l’authentification d’un service web. Claude Code écrit le code, et Codex rédige la documentation.

## Avant de commencer {#before-you-begin}

- Un dépôt Git avec au moins un commit, sur la machine qui exécute vos agents.
- Deux agents qui fonctionnent dans LeapMux. Vous pouvez aussi démarrer deux fois le même agent.
- Deux tâches qui modifient des fichiers différents. Des agents qui modifient les mêmes lignes provoquent un conflit au moment de la fusion.

## Dans l’application {#in-the-app}

1. Cliquez sur **New Agent** dans la barre d’onglets, ou appuyez sur `⌘N` / `Ctrl+N`, et choisissez le dossier de votre dépôt.
2. Cliquez sur le bouton qui affiche la branche, par exemple `main · Use Current State`, et choisissez **Create New Worktree**.
3. Saisissez `rate-limit` dans **Branch name** et vérifiez que **Base branch** indique `main`.
4. Sélectionnez Claude Code sous la zone de saisie, puis sélectionnez **Keep Draft**.
5. Saisissez la première tâche, puis cliquez sur **Send** :

   ```text
   Add a rate limit to the login endpoint. Change only src/ and test/. Install the dependencies first. Run npm test, and do not commit.
   ```

   L’agent démarre en arrière-plan, et le lanceur reste ouvert.
6. Saisissez `rate-limit-docs` dans **Branch name**, sélectionnez Codex, saisissez la deuxième tâche, puis cliquez sur **Send** :

   ```text
   Describe the rate limit of the login endpoint in docs/login.md: at most 10 attempts in 5 minutes. Change only docs/, and do not commit.
   ```

La barre latérale gauche affiche maintenant une ligne par branche, avec l’onglet de son agent. Vous pouvez travailler sur autre chose. Appuyez sur `⇧⌘A` / `Ctrl+Shift+A` pour accéder au prochain onglet qui requiert votre attention, et répondez à sa question ou à sa demande d’approbation.

Lorsque les deux agents ont terminé, finalisez le travail :

1. Relisez chaque branche. La page [Relire une modification et envoyer des commentaires](/docs/guides/review-a-change/) explique comment procéder.
2. Demandez à chaque agent de valider son travail dans un commit.
3. Ouvrez un onglet de terminal dans le checkout principal et fusionnez les branches. Remplacez `npm test` par la commande de vérification de votre projet :

   ```sh
   git switch main
   git merge rate-limit
   git merge rate-limit-docs
   npm test
   ```

4. Fermez l’onglet de chaque agent et choisissez **Delete Worktree** dans la boîte de dialogue. Cette action supprime aussi la branche, dont vous n’avez plus besoin après la fusion.

## Avec un agent coordinateur {#with-one-coordinator}

Un agent peut effectuer ces étapes à votre place. [Installez les Agent Skills](/docs/cli/agent-skills/), démarrez un agent dans le dépôt et envoyez ce message :

```text
/leapmux-delegate Split this work over two agents, each in its own worktree from main:
1. Add a rate limit to the login endpoint in src/, with tests.
2. Describe the rate limit in docs/login.md.
Check that npm test passes on the combined result. Tell me what is ready to merge.
```

Les nouveaux agents s’ouvrent dans des onglets enfants sous l’agent coordinateur. Celui-ci répond à leurs questions courantes, relit leurs modifications et vous demande votre accord avant toute action risquée. Si vous avez défini un [rôle](/docs/workspace/shared-memory/#give-an-agent-a-role) avec plusieurs agents, vous pouvez aussi demander à plusieurs agents de comparer des approches avec ce rôle :

```text
/leapmux-council --role Architect Compare Redis and in-memory storage for the login rate limit.
```

{{< video-clip src="agent-team" alt="Un agent divise sa tuile en grille et démarre trois agents dans ses onglets enfants, chacun dans son propre worktree Git. Les onglets enfants apparaissent sous le sien dans la barre latérale. Chacun de ces agents modifie un fichier, et le premier agent présente leurs résultats." caption="Un agent en démarre trois autres, les attend et présente les résultats." >}}

## Depuis la ligne de commande {#from-the-command-line}

Ouvrez un onglet de terminal de LeapMux dans le checkout principal, sur la branche `main`. Les commandes utilisent alors cette machine et ce dépôt.

Démarrez les deux agents et conservez leurs ID :

```sh
A=$(leapmux agent open --provider claude --worktree rate-limit --base main -q \
  --message "Add a rate limit to the login endpoint in src/, with tests. Install the dependencies first, run npm test, and commit.")
B=$(leapmux agent open --provider codex --worktree rate-limit-docs --base main -q \
  --message "Describe the rate limit of the login endpoint in docs/login.md, and commit.")
```

Chaque agent démarre avec vos [paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults) (autorisations **Smart** par défaut), ce qui réduit le nombre de questions. La page [Autorisations et approbations](/docs/agents/permissions/) explique ce comportement.

Attendez que chaque agent ait terminé ou ait besoin d’une réponse :

```sh
leapmux agent wait "$A" "$B" --timeout 30m
leapmux agent requests "$A" "$B"
```

Si la deuxième commande affiche une demande, répondez-y dans l’onglet de l’agent ou avec `leapmux agent approve "$A"`. Exécutez ensuite de nouveau les deux commandes.

Lisez les deux modifications, fusionnez-les et lancez votre vérification :

```sh
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit -q)"
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit-docs -q)"
git merge rate-limit
git merge rate-limit-docs
npm test
```

Fermez les onglets et supprimez les worktrees ainsi que leurs branches. `worktree remove` refuse de supprimer des commits qui n’existent nulle part ailleurs, comme ceux d’une branche que vous n’avez ni fusionnée ni poussée :

```sh
leapmux agent close "$A" "$B" --worktree keep
leapmux worktree remove branch:rate-limit
leapmux worktree remove branch:rate-limit-docs
```

## Étapes suivantes {#next-steps}

- [Vérifier le travail mené en parallèle avant de fusionner](/docs/guides/verify-parallel-work/) : testez le résultat combiné avant de toucher à `main`.
- [Demander un deuxième avis](/docs/guides/second-opinion-review/) : faites relire le résultat par un autre agent.
- [Fermer et supprimer des worktrees](/docs/workspace/close-and-delete-worktrees/) : conservez ou supprimez le travail, et trouvez les anciens worktrees.
