---
title: "Attendre des agents, des terminaux et des événements"
description: "Poursuivez un script dès qu’un agent répond, interroge ou termine, qu’une commande de terminal finit ou qu’un événement survient dans vos espaces de travail."
type: docs
weight: 3
source_blob: 3166896104ddb330e24fae17bc949c17e8e27cb9
---

Un script doit souvent attendre : la réponse d’un agent, la fin d’un build ou une question. Les commandes de cette page attendent sans boucle `sleep`, car LeapMux avertit la commande lorsqu’il se passe quelque chose.

| Vous attendez | Commande à utiliser |
| --- | --- |
| La réponse à un message | [`leapmux agent send --wait`](#ask-an-agent-and-wait-for-the-reply) |
| Plusieurs agents qui travaillent en même temps | [`leapmux agent wait`](#wait-for-several-agents) |
| Un programme dans un onglet de terminal | [`leapmux terminal wait`](#wait-for-a-terminal) |
| Un programme sans terminal, et son code de sortie | [`leapmux worker exec`](/docs/cli/remote-commands/) |
| Tout événement dans vos espaces de travail | [`leapmux events`](#follow-events) |

Les exemples s’exécutent dans un onglet de LeapMux. Dans votre propre terminal, [choisissez d’abord où s’ouvrent les nouveaux onglets](/docs/cli/cli-guide/#where-a-new-tab-opens). Remplacez `npm test` par la commande de votre projet.

## Interroger un agent et attendre la réponse {#ask-an-agent-and-wait-for-the-reply}

1. Démarrez un agent et conservez son ID :

   ```sh
   A=$(leapmux agent open --provider claude -q)
   ```

2. Envoyez un message et attendez :

   ```sh
   leapmux agent send "$A" "Run npm test. Which tests fail, and why?" --wait --timeout 10m
   ```

Si l’agent travaille déjà lorsque vous envoyez le message, le message attend dans la file d’attente jusqu’à la fin du tour en cours. La commande affiche la dernière réponse de l’agent. Avec `--all`, elle affiche toutes les réponses. Indiquez toujours `--timeout` : sans cette option, la commande attend sans limite.

Le code de sortie indique au script ce qui s’est passé :

| Code de sortie | Ce qui s’est passé | Que faire |
| --- | --- | --- |
| 0 | L’agent a terminé son tour, et la réponse se trouve sur la sortie standard. | Continuez. |
| 5 | L’agent attendait déjà une réponse : la commande n’a donc pas envoyé votre message. | Répondez à l’agent, puis envoyez de nouveau le message. |
| 6 | Le délai est écoulé, l’agent vous demande quelque chose ou son tour a échoué. | N’envoyez pas le message une seconde fois. Consultez `leapmux agent requests "$A"` et `leapmux agent messages "$A"`. |

`leapmux agent open --wait "Run npm test."` effectue les deux étapes en une seule commande. Avec `-q`, elle affiche l’ID de l’agent au lieu de la réponse, une fois l’attente terminée.

### Obtenir la réponse au format JSON {#get-the-reply-as-json}

Un script ne peut pas se fier à du texte libre. Donnez à la commande un [schéma JSON](https://json-schema.org/), et elle n’acceptera qu’une réponse conforme :

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/tests.schema.json" <<'JSON'
{
  "type": "object",
  "required": ["passed", "failures"],
  "properties": {
    "passed": { "type": "boolean" },
    "failures": { "type": "array", "items": { "type": "string" } }
  }
}
JSON

leapmux agent send "$A" "Run npm test, and report the result." \
  --wait --timeout 10m --output-schema "$LEAPMUX_DIR/tmp/tests.schema.json" \
  > "$LEAPMUX_DIR/tmp/tests.json" &&
  jq -r '.failures[]' "$LEAPMUX_DIR/tmp/tests.json"
```

Si une réponse n’est pas conforme, la commande envoie les erreurs à l’agent et attend une nouvelle réponse, au maximum deux fois. `--schema-retries` modifie ce nombre, jusqu’à 10. Si aucune réponse n’est conforme, la commande se termine avec le code 6.

`$LEAPMUX_DIR` est [un dossier destiné à ce type de fichiers](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir), que LeapMux définit dans chaque onglet.

## Attendre plusieurs agents {#wait-for-several-agents}

Démarrez les agents avec leurs tâches, puis attendez le premier qui a besoin de vous :

```sh
A=$(leapmux agent open --provider claude --message "Fix the failing login test" -q)
B=$(leapmux agent open --provider codex --message "Update docs/login.md" -q)
leapmux agent wait "$A" "$B" --any --timeout 30m
```

```text
AGENT     STATE             REACHED  REASON   REQUESTS
87a19d5f  waiting_for_user  true     request  3kQ9xZ1b
5c2e0b91  working           false    -        -
```

Consultez **REASON** dans chaque ligne qui contient `true` :

- **`idle` :** l’agent a terminé. Lisez sa réponse avec `leapmux agent messages <agent>`, et n’incluez pas cet agent dans l’attente suivante.
- **`request`** ou **`waiting_for_user` :** l’agent vous demande quelque chose. Affichez sa demande avec `leapmux agent requests <agent>`. Répondez-y avec `leapmux agent approve`, `leapmux agent deny` ou `leapmux agent answer`, puis attendez de nouveau. Tant que vous n’avez pas répondu, l’attente suivante se termine aussitôt pour la même demande.

Sans `--any`, la commande attend que chaque agent ait atteint l’un de ces états. Pour n’attendre qu’un seul état, ajoutez `--until`, par exemple `--until idle`. La section [`leapmux agent wait`](/docs/reference/commands/agents/#leapmux-agent-wait) répertorie les états.

Dans un onglet d’agent, `leapmux agent wait children` attend tous les agents que cet agent a démarrés. Un agent ne peut pas se cibler lui-même avec cette commande.

## Attendre un terminal {#wait-for-a-terminal}

Utilisez un onglet de terminal lorsque vous voulez observer le programme, ou lorsque le programme a besoin d’un écran. Ouvrez-en d’abord un :

```sh
T=$(leapmux terminal open -q)
```

Chacune des attentes ci-dessous se termine avec le code 6 si le délai `--timeout` expire avant que la condition soit remplie.

### Attendre une ligne de texte {#wait-for-a-line-of-text}

Cette commande démarre un serveur de développement et se termine lorsqu’une ligne contient `Local:`. Le serveur continue de s’exécuter :

```sh
leapmux terminal run "$T" 'npm run dev' --wait --text 'Local:' --timeout 1m
```

L’attente n’examine que la sortie qui suit votre commande. Elle ignore le texte que le terminal affichait auparavant, ainsi que la ligne de commande elle-même. Vous pouvez donc exécuter de nouveau la même commande, ou terminer chaque commande par le même marqueur, comme `echo DONE`. `--regex` accepte un motif, comme `'^Local:'`.

Si un autre programme s’exécute encore dans le terminal, sa sortie compte aussi.

Pour examiner aussi le texte qu’un terminal affiche déjà, utilisez `leapmux terminal wait "$T" --text 'Local:'`.

### Attendre la fin d’un programme {#wait-for-the-end-of-a-program}

La commande doit mettre fin au shell avec `exit`. L’attente affiche alors le code de sortie du programme :

```sh
T2=$(leapmux terminal open --command 'npm test; exit' -q)
CODE=$(leapmux terminal wait "$T2" --exit --timeout 15m)
echo "npm test ended with ${CODE:-unknown}"
leapmux terminal close "$T2" --worktree keep
```

Le code de sortie de `terminal wait` lui-même est 0 lorsque le shell a pris fin, même si les tests ont échoué. Un script doit donc vérifier `$CODE`. Si vous n’avez pas besoin d’un onglet, utilisez [`leapmux worker exec`](/docs/cli/remote-commands/#run-a-program), qui renvoie le code de sortie du programme.

### Attendre un changement à l’écran {#wait-until-the-screen-changes}

Utilisez cette méthode pour un programme que vous contrôlez touche par touche. Cet exemple saisit `h`, qui affiche l’aide de nombreux serveurs de développement. La position (offset) vous garantit de ne manquer aucune sortie produite avant le début de l’attente :

```sh
OFFSET=$(leapmux terminal read "$T" --json | jq -r .data.screen_end_offset)
leapmux terminal send "$T" "h" --key enter
leapmux terminal wait "$T" --change --after-offset "$OFFSET" --timeout 30s
```

## Suivre les événements {#follow-events}

`leapmux events` affiche une ligne pour chaque événement : un onglet s’ouvre, un agent termine son tour ou pose une question, un programme prend fin dans un terminal. La commande s’exécute jusqu’à ce que vous appuyiez sur `Ctrl+C`.

```sh
leapmux events --kind agent.turn_end,agent.request
```

- `--kind` sélectionne des événements par nom, ou une famille comme `agent`, `terminal` ou `automation` (`automation.created`, `automation.run_started`, `automation.run_ended`, `automation.check_failed`, `automation.condition_failed`). La section [`leapmux events`](/docs/reference/commands/workers-and-events/#leapmux-events) les répertorie tous.
- `--workspace` limite les événements à un seul espace de travail, même archivé. `--tab` les limite à un seul onglet.
- `--limit 1` met fin à la commande après le premier événement que `--kind` sélectionne, et `--timeout` y met fin au bout d’un certain temps.
- `--json` affiche une ligne JSON pour chaque événement. Les champs se trouvent dans `.data`, comme `.data.kind`, `.data.tab_id` et `.data.summary`.
- Les événements dont le nom est du type `stream.ready` ou `stream.gap` concernent la connexion elle-même. Avec `--kind`, ils sont envoyés sur la sortie d’erreur standard, afin que votre script ne lise que les événements qu’il a sélectionnés.

`leapmux events` n’affiche que les changements. Pour lire l’état actuel, utilisez `leapmux tree` ou `leapmux agent list`.

### Reprendre après une interruption {#continue-after-an-interruption}

Avec `--checkpoint`, la commande enregistre sa position dans un fichier. L’exécution suivante avec le même fichier et la même valeur de `--kind` reprend à cet endroit et affiche ce qui s’est passé entre-temps :

```sh
leapmux events --kind agent.request --json \
  --checkpoint "${LEAPMUX_DIR:?}/tmp/requests.json"
```

- Ajoutez `--snapshot` pour afficher les événements manqués, puis quitter. Cette option est utile pour un script qui s’exécute à heures fixes.
- LeapMux conserve les événements des agents et des terminaux pendant 7 jours, dans la limite de 4 096 par onglet. Si votre script s’arrête plus longtemps, il peut perdre des événements. La commande signale alors `stream.gap`.
- Un événement peut être reçu deux fois si le script s’arrête pendant que la commande enregistre sa position. Les champs `journal_id`, `tab_stream_id` et `sequence` sont alors identiques les deux fois.

## Répéter une commande sans risque {#repeat-a-command-safely}

Lorsque la connexion est coupée pendant une commande, vous ne savez pas si l’agent a reçu votre message. Avec `--request-id`, vous pouvez exécuter de nouveau la même commande. LeapMux renvoie alors le résultat de la première exécution et n’envoie rien en double :

```sh
leapmux agent send "$A" "Write the release notes" --wait --timeout 10m \
  --request-id "release-notes-1.4"
```

Cette option fonctionne avec `agent send`, `agent open`, `agent fork` et `terminal run`. Trois règles s’appliquent :

- Utilisez un nouvel ID pour chaque nouveau message. Le même ID avec un autre texte échoue avec `conflict`.
- Répétez la commande lorsqu’elle a échoué avec le code de sortie 7. Le Hub ou la machine n’était pas disponible, et une nouvelle tentative peut réussir.
- Pour un message que vous planifiez avec `--at`, indiquez une heure absolue, comme `2026-12-24T09:00:00Z`. Une heure relative comme `+10m` diffère à chaque exécution.

Sans `--request-id`, LeapMux choisit un ID et l’affiche dans le message d’erreur. `leapmux agent request-status <agent> <request-id>` indique ce qu’est devenu un message.

## En cas de problème {#if-something-goes-wrong}

### Un agent n’a peut-être pas démarré {#an-agent-possibly-did-not-start}

Lorsque la connexion est coupée pendant l’exécution de `agent open` ou de `agent fork`, le message affiche une commande qui permet de vérifier le démarrage :

1. Exécutez la commande `leapmux agent launch-status …` indiquée dans le message.
2. Si elle affiche `ready`, l’agent existe. Si elle affiche `pending`, l’agent est encore en cours de démarrage. Si elle affiche `refused`, l’agent n’a pas démarré, et la sortie en donne la raison.
3. Si elle affiche `unknown`, la machine ne sait encore rien de la requête, mais celle-ci peut encore arriver. Exécutez la commande indiquée dans le message pour réessayer. Elle utilise le même ID de requête, ce qui évite de démarrer un second agent.

Le message n’affiche aucune commande pour réessayer lorsque vous avez utilisé `--file`, `--attach`, `--output-schema` ou l’entrée standard. Dans ce cas, vérifiez de nouveau l’état un peu plus tard.

### L’attente se termine aussitôt {#the-wait-ends-at-once}

- **`leapmux agent wait` :** un agent remplit déjà la condition. Par exemple, il attend encore la réponse à une question.
- **`--text` de `leapmux terminal wait` :** l’écran affiche déjà le texte. Pour n’attendre que la sortie d’une nouvelle commande, démarrez la commande avec [`leapmux terminal run --wait`](#wait-for-a-line-of-text).

## Pages associées {#related}

- [Commandes dans un onglet](/docs/cli/inside-a-tab/) : informez l’utilisateur et affichez la progression sur un onglet.
- [Référence de la CLI](/docs/reference/cli-reference/#exit-codes) : tous les codes de sortie et la marche à suivre pour chacun d’eux.
- [Exécuter des agents depuis la CI](/docs/guides/run-in-ci/) : un job complet.
