---
title: "Demander un deuxième avis"
description: "Faites relire une modification par un agent d’un autre fournisseur avant la fusion : application, skill /leapmux-review ou script avec réponse vérifiée."
type: docs
weight: 4
source_blob: 5a52a44534999d542fad4486db3787be3dd329cf
---

Un agent qui relit sa propre modification passe souvent deux fois à côté de la même erreur. Ce guide montre comment faire lire la modification par un deuxième agent, doté d’un modèle d’une autre entreprise, qui vous signale les erreurs qu’il y trouve.

Dans l’exemple, Claude Code a écrit la modification, et Codex la relit.

## Avant de commencer {#before-you-begin}

- Une modification sur une branche, validée dans un commit ou non.
- Un deuxième agent qui fonctionne dans LeapMux. Consultez la page [Agents pris en charge](/agents/).

## Dans l’application {#in-the-app}

1. Sélectionnez l’onglet de l’agent qui a écrit la modification. Un nouvel agent démarre alors dans le même dossier.
2. Cliquez sur **New Agent** dans la barre d’onglets. Conservez **Use Current State**, afin que l’agent relecteur voie les mêmes fichiers.
3. Sélectionnez Codex sous la zone de saisie.
4. Cliquez sur **More Agent Options** (**…**). Dans la liste **Settings**, ouvrez **Permissions** et sélectionnez **Read Only**. Codex vous demande alors votre accord avant de modifier un fichier. Pour un autre agent, conservez un mode qui vous demande votre accord.
5. Saisissez la tâche, puis cliquez sur **Send** :

   ```text
   Review the change on this branch against main, including the changes without a commit. Look for wrong conditions, missing error handling, and race conditions. Do not change any file. Report each problem with its file, its line, and an example that shows it.
   ```

6. Lisez le rapport et vérifiez chaque problème dans le code. Un agent relecteur peut aussi se tromper.
7. Sélectionnez dans la discussion la description d’un problème réel, puis cliquez sur **Copy**. Collez-la dans le composer du premier agent et demandez la correction.
8. Fermez l’onglet de l’agent relecteur. Le dossier et la modification sont conservés.

## Avec le skill {#with-the-skill}

L’agent qui a écrit la modification peut démarrer lui-même l’agent relecteur. [Installez les Agent Skills](/docs/cli/agent-skills/) et envoyez ce message dans l’onglet de cet agent :

```text
/leapmux-review --provider codex Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

L’agent relecteur s’ouvre dans un onglet enfant. Votre agent l’attend, compare chaque problème signalé avec le code et vous indique lesquels sont réels.

Pour exécuter en parallèle deux agents relecteurs de fournisseurs de modèles différents et regrouper leurs constats, passez `--reviewers 2` (ou répétez `--provider`) :

```text
/leapmux-review --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

Pour utiliser un [rôle](/docs/workspace/shared-memory/#give-an-agent-a-role) qui définit vos agents relecteurs préférés et vos instructions, passez `--role <role>` (avec `--reviewers <n>` pour limiter le nombre d’agents prêts du rôle à ouvrir) :

```text
/leapmux-review --role Reviewer --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

## Depuis un script {#from-a-script}

Un script a besoin d’une réponse qu’il puisse lire. Avec `--output-schema`, LeapMux vérifie que la réponse respecte un schéma JSON (JSON Schema). Si la réponse n’est pas conforme, LeapMux interroge de nouveau l’agent, au maximum deux fois.

Exécutez ces commandes dans un onglet de terminal de LeapMux, dans le dossier de la modification. LeapMux y définit `LEAPMUX_DIR` et indique à Git d’ignorer le dossier `tmp` du répertoire correspondant. Écrivez d’abord le schéma :

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/review-schema.json" <<'EOF'
{
  "type": "object",
  "required": ["verdict", "findings"],
  "properties": {
    "verdict": { "type": "string", "enum": ["approve", "changes_requested"] },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["severity", "file", "line", "problem"],
        "properties": {
          "severity": { "type": "string", "enum": ["high", "medium", "low"] },
          "file": { "type": "string" },
          "line": { "type": "integer" },
          "problem": { "type": "string" }
        }
      }
    }
  }
}
EOF
```

Démarrez ensuite l’agent relecteur et attendez sa réponse :

```sh
leapmux agent open --provider codex --title change-review --no-focus \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json" \
  --message "Review the change on this branch against main, including the changes without a commit. Do not change any file."
```

La commande affiche la réponse JSON et se termine avec le code `0`. Sans `--provider`, `--model`, `--effort` ou `--permissions`, `leapmux agent open` utilise vos [paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults). Elle se termine avec le code `6` lorsque le délai est écoulé, lorsque l’agent relecteur attend votre approbation ou lorsque aucune réponse n’est conforme au schéma. Dans ce cas, regardez ce dont l’agent relecteur a besoin :

```sh
leapmux agent requests title:change-review
leapmux agent messages title:change-review --limit 5
```

Répondez à l’agent relecteur, ou accordez-lui plus de temps. Demandez ensuite de nouveau la réponse, car LeapMux ne vérifie une réponse que lorsqu’une commande l’attend :

```sh
leapmux agent send title:change-review "Report the result now." \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"
```

À la fin, fermez l’agent relecteur. `--worktree keep` garantit que le dossier et la branche sont conservés :

```sh
leapmux agent close title:change-review --worktree keep
```

`leapmux skill show leapmux-review --reference review-schemas` affiche d’autres schémas, par exemple pour la relecture d’un plan.

## Étapes suivantes {#next-steps}

- [Relire une modification et envoyer des commentaires](/docs/guides/review-a-change/) : envoyez vos propres commentaires sur des lignes précises.
- [Exécuter des agents depuis la CI](/docs/guides/run-in-ci/) : exécutez un agent depuis un job de CI.
- [Agent Skills](/docs/cli/agent-skills/) : interrogez plusieurs agents sur une même décision difficile avec `/leapmux-council`.
