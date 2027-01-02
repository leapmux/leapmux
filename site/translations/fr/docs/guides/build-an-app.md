---
title: "Créer une application qui utilise LeapMux"
description: "Enregistrez une application, obtenez un jeton avec l’accord d’une personne et appelez un Hub LeapMux avec curl, puis voyez ce qui fonctionne ou non via HTTPS."
type: docs
weight: 8
source_blob: a616653965c2113bfdae0564d8ca0728180a3639
---

Ce guide part de zéro et vous mène à un premier appel fonctionnel : une application qui répertorie les espaces de travail d’une personne. Il n’utilise que `curl` et `openssl` : vous voyez donc chaque requête.

Un script personnel ne nécessite pas d’application. Utilisez dans ce cas la [commande `leapmux`](/docs/cli/cli-guide/). Une application est nécessaire lorsque d’autres personnes autorisent votre programme à utiliser leur compte LeapMux.

LeapMux n’a pas encore de version stable. Une nouvelle version peut modifier les appels décrits sur cette page.

## Avant de commencer {#before-you-start}

- Un Hub que vous pouvez ouvrir dans un navigateur. Il peut s’agir de votre propre ordinateur : exécutez `leapmux up` et utilisez l’adresse `http://localhost:4327`. Par défaut, LeapMux Desktop en mode Solo n’a pas d’adresse de ce type.
- Un compte sur ce Hub.
- Un shell avec `curl` et `openssl`.

## 1. Enregistrer l’application {#1-register-the-app}

1. Dans LeapMux, ouvrez **Preferences → Apps** et cliquez sur **Register an App**.
2. Saisissez un nom, par exemple `My first app`.
3. Dans le champ des adresses de redirection, saisissez `http://127.0.0.1/callback`. N’indiquez pas le port : pour `127.0.0.1` et `localhost`, LeapMux accepte tous les ports, et votre application peut donc utiliser un port libre à chaque démarrage. Pour tout autre hôte, l’adresse doit correspondre exactement, port compris.
4. Conservez le type **Public** et sélectionnez les autorisations `workspace:read` et `worker:read`.
5. Cliquez sur **Register** et confirmez votre identité si LeapMux vous le demande.

L’application apparaît dans la liste. Sous son nom, vous voyez l’ID client, une longue chaîne de lettres et de chiffres. Copiez-le.

## 2. Demander l’autorisation {#2-ask-for-permission}

Remplacez les deux premières valeurs et exécutez ces commandes dans votre shell :

```bash
HUB=https://hub.example.com
CLIENT_ID=<your-client-id>

REDIRECT=http://127.0.0.1:8976/callback
VERIFIER=$(openssl rand -hex 32)
CHALLENGE=$(printf '%s' "$VERIFIER" | openssl dgst -sha256 -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')
STATE=$(openssl rand -hex 16)

echo "$HUB/oauth/authorize?response_type=code&client_id=$CLIENT_ID&redirect_uri=$REDIRECT&state=$STATE&code_challenge=$CHALLENGE&code_challenge_method=S256"
```

1. Ouvrez dans votre navigateur l’adresse que la commande a affichée. LeapMux peut d’abord vous demander de vous connecter à votre compte ou de confirmer votre identité. Il affiche ensuite le nom de votre application et coche les deux autorisations.
2. Cliquez sur **Allow**.
3. Le navigateur affiche maintenant une erreur, car aucun programme n’écoute sur le port 8976. C’est normal. Une application réelle écouterait sur ce port. Regardez la barre d’adresse :

   ```text
   http://127.0.0.1:8976/callback?code=2gNL67mf...&state=9f1c...
   ```

4. Copiez le texte situé entre `code=` et `&state`. Vous disposez de {{< duration authorization-code-ttl >}} pour l’étape suivante.

Une application réelle vérifie aussi que `state` est égal à la valeur qu’elle a envoyée.

## 3. Obtenir un jeton {#3-get-a-token}

```bash
CODE=<the-code-that-you-copied>

curl -sS "$HUB/oauth/token" \
  -d grant_type=authorization_code \
  -d client_id="$CLIENT_ID" \
  -d code="$CODE" \
  -d code_verifier="$VERIFIER" \
  -d redirect_uri="$REDIRECT"
```

La réponse est au format JSON. Copiez la valeur de `access_token`. Elle commence par `lmx_a` et est valide pendant {{< duration access-token >}}. `refresh_token` vous permet d’en obtenir une nouvelle, comme le décrit la section [Actualiser un jeton](/docs/reference/oauth-api/#refresh-a-token).

## 4. Effectuer un appel {#4-make-a-call}

```bash
TOKEN=<your-access-token>

curl -sS "$HUB/leapmux.v1.WorkspaceService/ListWorkspaces" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{}'
```

Vous voyez vos espaces de travail non archivés :

```json
{"workspaces":[{"id":"6Je27Zdn...","createdBy":"UB6oYRKf...","archiveState":"WORKSPACE_ARCHIVE_STATE_ACTIVE","createdAt":"2026-12-22T09:03:14.744Z"}]}
```

La réponse ne contient aucun titre, car [seuls les Workers conservent les titres](/docs/security/trust-model/#how-leapmux-protects-workspace-titles). Un Worker les renvoie par le canal chiffré, avec la méthode `ListWorkspaceInfo`. La commande `leapmux workspace list` s’en charge pour vous lorsque l’un de vos Workers est en ligne.

Tous les appels ont cette forme ([protocole Connect](https://connectrpc.com/docs/protocol/)) :

- **Méthode :** toujours `POST`.
- **Chemin :** `/leapmux.v1.<Service>/<Method>`. Les fichiers de [`proto/leapmux/v1`](https://github.com/leapmux/leapmux/tree/main/proto/leapmux/v1) répertorient tous les services, toutes les méthodes et tous les champs.
- **Corps :** un objet JSON qui contient les champs de la requête. Envoyez `{}` si vous n’avez besoin d’aucun champ. Un corps vide est une erreur.
- **Réponse :** un objet JSON avec des noms comme `createdAt`. Un champ vide est absent : un compte sans espace de travail renvoie donc `{}`. Un nombre de 64 bits est une chaîne de caractères.

Vous pouvez aussi générer un client typé à partir de ces fichiers avec une bibliothèque Connect pour votre langage.

## Ce qui fonctionne via HTTPS {#what-works-over-https}

Le Hub ne répond qu’aux appels qu’il peut traiter lui-même. Les agents, les terminaux et les fichiers se trouvent sur un Worker, et un programme n’y accède que par le canal chiffré de bout en bout.

| Autorisation | Via HTTPS | Par le canal chiffré |
| --- | --- | --- |
| `account:read`, `account:write` | Le profil et les préférences du compte | Rien |
| `workspace:read`, `workspace:write` | Les espaces de travail, la disposition et la liste des onglets qui existent | Les titres des espaces de travail, les notifications et le texte d’état d’un onglet |
| `worker:read` | La liste des Workers et leur état (en ligne ou non) | Le nom et le système d’un Worker, ainsi que le canal lui-même |
| `worker:admin` | Les clés d’enregistrement et la suppression d’un Worker | Un nouveau nom, un redémarrage et les machines via SSH |
| `memory:read`, `memory:write` | Rien | La [mémoire partagée](/docs/workspace/shared-memory/) et les rôles |
| `automation:read`, `automation:write` | Rien | Les [automatisations](/docs/automations/), leurs événements et leurs exécutions |
| `agent:*`, `artifact:*`, `browser:*`, `file:*`, `terminal:*` | La fermeture d’un onglet de ce type, avec `workspace:write` et `worker:read` en plus | Tout le reste |
| `computer:*` | Rien | Tout |
| `git:*`, `tunnel:open`, `worker:exec`, `worker:setup` | Rien | Tout |
| `admin:*` | Tout, sauf [six actions](/docs/security/authentication/#elevation-on-the-command-line), comme la création d’un compte. L’utilisateur doit être administrateur, et la plupart des appels nécessitent un [step-up](/docs/reference/oauth-api/#step-up) (confirmation supplémentaire de l’identité). | |

LeapMux ne propose aucune bibliothèque cliente pour le canal chiffré. Pour ces appels, faites exécuter la [commande `leapmux`](/docs/cli/cli-guide/) par votre application, avec le jeton de la personne. Exécutez cet exemple dans un shell en dehors de LeapMux. La première ligne attribue à l’application un dossier pour ses propres paramètres et sa propre authentification :

```bash
export LEAPMUX_CONTROL_CONFIG_DIR="$PWD/leapmux-app"
printf '%s' "$TOKEN" | leapmux auth login --hub "$HUB" --with-token
leapmux worker list
```

Vous voyez les Workers de la personne. Leurs noms arrivent par le canal chiffré, ce que `worker:read` autorise. Une commande comme `leapmux agent list` nécessite aussi `agent:read`. L’authentification expire en même temps que le jeton d’accès : répétez-la donc après chaque actualisation.

[`leapmux rpc`](/docs/reference/commands/auth-and-session/) appelle directement une méthode d’un Worker.

## En cas de problème {#if-something-goes-wrong}

| Réponse | Raison |
| --- | --- |
| `401` avec `unauthenticated` | Le jeton est incorrect ou a expiré. Actualisez-le. |
| `403` avec `this app was not granted the ... permission` | L’utilisateur n’a pas accordé cette autorisation, ou elle ne figure pas dans l’enregistrement. Recommencez à l’étape 2 avec les bonnes autorisations. |
| `403` avec `this app's authorization does not cover ...` | [Aucune application ne peut effectuer cette action.](/docs/security/authentication/#what-an-app-can-never-do) |
| `200` avec une page HTML | Le Hub ne dispose pas de cette méthode. Vérifiez l’orthographe. Pour une méthode d’un Worker, utilisez le canal chiffré. |
| `invalid_grant` à l’étape 3 | Le code date de plus de {{< duration authorization-code-ttl >}}, a déjà été utilisé ou appartient à un autre `VERIFIER`. Recommencez à l’étape 2. |

## Étapes suivantes {#next-steps}

- La page [API OAuth](/docs/reference/oauth-api/) contient toutes les requêtes et le flux pour un ordinateur sans navigateur.
- La page [Autorisation des applications](/docs/self-hosting/app-authorization/) explique chaque autorisation et la façon dont un administrateur met votre application à la disposition de tout le monde.
- La page [Attendre des agents, des terminaux et des événements](/docs/cli/waits-and-events/) montre comment attendre un agent avec la commande `leapmux`.
