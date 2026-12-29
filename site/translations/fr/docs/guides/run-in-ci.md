---
title: "Exécuter des agents depuis la CI"
description: "Compilez et testez un commit sur votre machine depuis un job de CI, faites relire la modification par un agent, et faites échouer le job en cas de problème."
type: docs
weight: 6
source_blob: fd07e8750d5a4294b3e9d4146c60e515be7cfb98
---

Ce guide montre comment créer un job GitHub Actions qui utilise l’une de vos propres machines. Le job y compile et teste un commit, puis un agent relit la modification. Le job échoue lorsque les tests échouent ou lorsque l’agent trouve un bug grave.

Vous pouvez utiliser les mêmes commandes dans tout autre système de CI. Si vous souhaitez simplement exécuter un agent selon un calendrier ou lorsqu’une commande de vérification échoue sur votre propre machine, utilisez une [automatisation](/docs/automations/) plutôt qu’un exécuteur CI externe.

## Avant de commencer {#before-you-begin}

- Un [Hub auquel le runner de CI peut accéder](/docs/guides/host-a-hub/) via HTTPS. Les exemples utilisent `https://hub.example.com`.
- Un administrateur de ce Hub, qui crée un jeton à l’étape 1.
- L’une de vos machines, connectée à ce Hub en tant que [Worker](/docs/machines/workers/). Le Worker est le programme qui y exécute les agents. Dans les exemples, la machine s’appelle `build-box`. Elle dispose des éléments suivants :
  - Claude Code, installé et connecté à votre compte
  - Un clone du dépôt dans `/srv/app`, où `git fetch` fonctionne sans mot de passe
  - Un dossier `/srv/ci`, dans lequel le compte qui exécute LeapMux peut écrire
- Un espace de travail intitulé `CI`, que vous créez dans l’application avec le compte auquel appartient `build-box`.

{{< callout type="warning" >}}
Le job exécute des commandes sur votre machine avec vos droits. Utilisez-le uniquement pour les commits de personnes en qui vous avez confiance, et jamais pour des pull requests qui proviennent de forks.
{{< /callout >}}

## 1. Créer un jeton {#1-create-a-token}

Un jeton appartient à un seul compte et n’accède qu’aux Workers et aux espaces de travail de ce compte. Un administrateur du Hub le crée pour le compte auquel appartient `build-box`. Dans cet exemple, il s’agit d’`alice`.

Sur un ordinateur doté d’un navigateur web, de la commande `leapmux` et de `jq`, l’administrateur exécute ces commandes dans une nouvelle fenêtre de terminal, en dehors de LeapMux :

```sh
export LEAPMUX_CONTROL_CONFIG_DIR="$(mktemp -d)"
leapmux auth login --hub https://hub.example.com \
  --scope "admin:users workspace:write agent:write worker:exec git:read"
leapmux admin api-token issue alice --hub https://hub.example.com \
  --installation-name "CI of app" --ttl 7776000 \
  --scope "workspace:write agent:write worker:exec git:read" --json |
  jq -r '.data.access_token // .error.message'
leapmux auth logout --hub https://hub.example.com
```

La troisième commande peut ouvrir de nouveau le navigateur pour confirmer votre identité. Elle affiche ensuite le jeton une seule fois, ou la raison de son échec. La dernière commande déconnecte l’administrateur, et le jeton reste valide.

- La première ligne crée un nouveau dossier vide pour cette authentification. Sans cette ligne, la nouvelle authentification remplace votre authentification habituelle.
- L’authentification doit inclure toutes les autorisations du jeton, car personne ne peut accorder plus d’autorisations qu’il n’en possède.
- `--ttl 7776000` rend le jeton valide pendant 90 jours, et la durée maximale est de {{< duration absolute-cap >}}. Le jeton ne se renouvelle pas de lui-même : créez-en donc un nouveau avant son expiration.

Enregistrez le jeton en tant que secret `LEAPMUX_TOKEN` du dépôt sur GitHub.

## 2. Ajouter le job {#2-add-the-job}

Enregistrez ce fichier sous `.github/workflows/check.yaml`. Modifiez les valeurs sous `env`, la commande de compilation et le texte destiné à l’agent :

```yaml
name: Build and review
on:
  push:
    branches-ignore: [main]

jobs:
  check:
    runs-on: ubuntu-latest
    timeout-minutes: 60
    env:
      LEAPMUX_HUB: https://hub.example.com
      WORKER: name:build-box
      REPO: /srv/app
      CHECKOUT: /srv/ci/${{ github.run_id }}-${{ github.run_attempt }}
    steps:
      - name: Install LeapMux and sign in
        env:
          LEAPMUX_TOKEN: ${{ secrets.LEAPMUX_TOKEN }}
        run: |
          curl -fsSL https://leapmux.dev/install.sh | sh
          export LEAPMUX_CONTROL_CONFIG_DIR="$RUNNER_TEMP/leapmux"
          printf '%s' "$LEAPMUX_TOKEN" |
            "$HOME/.local/bin/leapmux" auth login --hub "$LEAPMUX_HUB" --with-token
          echo "LEAPMUX_CONTROL_CONFIG_DIR=$LEAPMUX_CONTROL_CONFIG_DIR" >> "$GITHUB_ENV"
          echo "$HOME/.local/bin" >> "$GITHUB_PATH"

      - name: Check out the commit on the Worker
        run: |
          leapmux worker exec "$WORKER" --dir "$REPO" -- git fetch origin main "$GITHUB_SHA"
          leapmux worker exec "$WORKER" --dir "$REPO" -- git worktree add --detach "$CHECKOUT" "$GITHUB_SHA"

      - name: Build and test
        run: |
          leapmux worker exec "$WORKER" --dir "$CHECKOUT" --timeout 30m -- \
            bash -lc 'npm ci && npm test'

      - name: Review the change
        run: |
          AGENT=$(leapmux agent open --provider claude --permissions smart -q \
            --worker "$WORKER" --workspace title:CI --dir "$CHECKOUT" \
            --title "Review $GITHUB_RUN_ID" \
            --request-id "open-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT")
          echo "AGENT=$AGENT" >> "$GITHUB_ENV"
          cat > schema.json <<'JSON'
          {
            "type": "object",
            "required": ["blocking", "summary"],
            "properties": {
              "blocking": { "type": "boolean" },
              "summary": { "type": "string" }
            }
          }
          JSON
          leapmux agent send "$AGENT" --wait --timeout 15m --output-schema schema.json \
            --request-id "review-$GITHUB_RUN_ID-$GITHUB_RUN_ATTEMPT" \
            "Review the change from origin/main to HEAD. Do not change files. Set blocking to true only for a bug that must be fixed before the merge." \
            > review.json
          cat review.json
          jq -e '.blocking | not' review.json

      - name: Clean up
        if: always()
        run: |
          [ -z "$AGENT" ] || leapmux agent close "$AGENT" --worktree keep --allow-busy || true
          leapmux worker exec "$WORKER" --dir "$REPO" -- git worktree remove --force "$CHECKOUT"
```

Poussez une branche. Le job affiche la sortie des tests, puis la relecture au format JSON. Pendant que l’agent travaille, vous le voyez aussi dans un onglet de l’espace de travail `CI`.

## Fonctionnement du job {#how-the-job-works}

- **`worker exec` renvoie le code de sortie du programme.** Un test en échec fait donc échouer l’étape.
- **Le commit reçoit son propre dossier sur le Worker.** Deux jobs peuvent s’exécuter en même temps, et votre clone dans `/srv/app` reste inchangé.
- **La réponse est vérifiée.** Avec `--output-schema`, la réponse est au format JSON et respecte le schéma, sinon la commande échoue. `jq -e` fait échouer l’étape lorsque `blocking` vaut `true`.
- **Personne ne répond aux questions.** Si l’agent demande une approbation, `agent send` s’arrête avec le code de sortie 6. Avec `--permissions smart`, l’agent pose moins de questions. Consultez la page [Autorisations et approbations](/docs/agents/permissions/).
- **Le jeton reste valide.** Le job n’exécute pas `leapmux auth logout`, car cette commande invalide le jeton pour tous les jobs suivants.

Toute personne qui possède le jeton peut exécuter des programmes sur tous les Workers du compte de ce jeton. Attribuez à chaque dépôt son propre jeton, afin de pouvoir en révoquer un seul. Pour révoquer un jeton, connectez-vous à LeapMux dans un navigateur avec le compte du jeton (`alice`), ouvrez **Preferences → Apps**, puis cliquez sur **Revoke** à côté du nom du jeton, `CI of app`. Si vous changez le mot de passe de ce compte, tous ses jetons sont aussi invalidés.

## En cas de problème {#if-something-goes-wrong}

| Code de sortie | Cause | Que faire |
| --- | --- | --- |
| 3 | Le jeton a expiré ou a été révoqué, ou il lui manque une autorisation. | Créez un nouveau jeton. |
| 4 | Le compte du jeton n’a pas de Worker `build-box` ou pas d’espace de travail `CI`. | Vérifiez les noms et le compte. |
| 6 | L’agent a posé une question, le délai est écoulé ou aucune réponse n’est conforme au schéma. | Ouvrez l’onglet dans l’espace de travail `CI` pendant l’exécution du job, ou confiez une tâche plus claire à l’agent. |
| 7 | Le Worker est hors ligne. | Démarrez-le et exécutez de nouveau le job. |

- **L’erreur est `version_mismatch` :** le job installe la version la plus récente de LeapMux, et votre Hub ou `build-box` utilise une version plus ancienne. [Mettez les deux à niveau](/docs/self-hosting/upgrade-backup-remove/). Pour que le job utilise la même version que votre Hub, définissez [`LEAPMUX_VERSION`](/docs/getting-started/installation/#install-the-leapmux-command) pour le script d’installation. Une préversion disparaît après la publication de trois préversions plus récentes : cette solution n’est donc durable qu’avec une version stable.
- **Le Worker ne trouve pas `npm` :** `bash -lc` lit le profil du compte. Dans ce profil, ajoutez le répertoire du programme au `PATH`.
- **`git fetch` échoue :** le compte sur le Worker a besoin de son propre accès au dépôt, par exemple d’une clé de déploiement.

## Étapes suivantes {#next-steps}

- [Attendre des agents, des terminaux et des événements](/docs/cli/waits-and-events/) : découvrez d’autres façons d’attendre un agent.
- [Exécuter des commandes sur une autre machine](/docs/cli/remote-commands/) : copiez des fichiers et distinguez l’échec d’un programme de l’échec d’une connexion.
- [Référence de la CLI](/docs/reference/cli-reference/#exit-codes) : consultez tous les codes de sortie.
