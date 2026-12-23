---
title: "API OAuth"
description: "Toutes les requêtes OAuth 2.1 acceptées par un Hub LeapMux : code d’autorisation avec PKCE, code d’appareil, actualisation, révocation, step-up et erreurs."
type: docs
weight: 4
llms_full: false
source_blob: 1d660e99497ecfb46e9727913a21f2fab4630803
---

Cette page spécifie comment un programme obtient et renouvelle l’accès à un compte d’un Hub LeapMux, et comment il y met fin. Pour écrire votre première application, commencez par la page [Créer une application qui utilise LeapMux](/docs/guides/build-an-app/). Un administrateur trouvera les règles relatives aux applications dans la page [Autorisation des applications](/docs/self-hosting/app-authorization/).

Le Hub est un serveur d’autorisation OAuth 2.1. Il met en œuvre PKCE (RFC 7636), les applications natives (RFC 8252), l’autorisation d’appareil (RFC 8628), la révocation (RFC 7009), l’enregistrement dynamique (RFC 7591) et les documents de métadonnées des RFC 8414 et 9728.

Les exemples utilisent le Hub `https://hub.example.com`.

## Choisir un flux {#choose-a-flow}

| Votre objectif | Flux |
| --- | --- |
| Obtenir un accès lorsque le programme peut ouvrir un navigateur sur le même ordinateur, ou s’exécute sur un serveur web | [Code d’autorisation avec PKCE](#authorization-code-with-pkce) |
| Obtenir un accès sur un ordinateur sans navigateur, comme un serveur ou un conteneur | [Autorisation d’appareil](#device-authorization) |
| Effectuer une action sensible avec des identifiants que vous possédez déjà | [Step-up (confirmation supplémentaire de l’identité)](#step-up) |

```mermaid
sequenceDiagram
  autonumber
  participant App as Votre application
  participant Browser as Navigateur de l’utilisateur
  participant Hub as Hub LeapMux

  rect rgba(59, 130, 246, 0.08)
    note over App,Hub: Code d’autorisation avec PKCE
    App->>Browser: Ouvrir /oauth/authorize avec un code challenge
    Browser->>Hub: L’utilisateur se connecte et autorise l’application
    Hub-->>Browser: Redirection vers l’application avec un code
    Browser-->>App: code, state
    App->>Hub: POST /oauth/token avec le code et le code verifier
    Hub-->>App: access_token, refresh_token
  end

  rect rgba(16, 185, 129, 0.08)
    note over App,Hub: Autorisation d’appareil
    App->>Hub: POST /oauth/device-authorization
    Hub-->>App: device_code, user_code, verification_uri
    Browser->>Hub: L’utilisateur saisit le code et autorise l’application
    loop Toutes les 5 secondes
      App->>Hub: POST /oauth/token avec le code d’appareil
      Hub-->>App: authorization_pending, puis les jetons
    end
  end
```

## Points de terminaison {#endpoints}

| Point de terminaison | Corps | Appelant |
| --- | --- | --- |
| `GET /.well-known/oauth-authorization-server` | | Tout le monde |
| `GET /.well-known/oauth-protected-resource` | | Tout le monde |
| `POST /oauth/register` | JSON, 16 Kio au maximum | Tout le monde, si le Hub l’autorise |
| `GET /oauth/authorize` | | Le navigateur de l’utilisateur |
| `POST /oauth/consent` | Formulaire | La page de consentement du Hub |
| `POST /oauth/device-authorization` | Formulaire | L’application |
| `GET` et `POST /oauth/device` | Formulaire | Le navigateur de l’utilisateur |
| `POST /oauth/token` | Formulaire | L’application |
| `POST /oauth/step-up` | Formulaire (facultatif) | L’application, avec son jeton d’accès |
| `GET /oauth/credential` | | L’application, avec son jeton d’accès |
| `POST /oauth/revoke` | Formulaire | L’application |
| `GET /oauth/apps/<client-id>/icon` | | La page de consentement, pour une application vérifiée |

« Formulaire » désigne `application/x-www-form-urlencoded`.

**Le Hub n’envoie aucun en-tête CORS.** Le code JavaScript d’une page d’une autre origine ne peut appeler ni ces points de terminaison ni l’API. Pour une application web, appelez le Hub depuis votre propre serveur, avec une application Confidential.

Un proxy placé devant le Hub doit laisser passer `/oauth/` et `/.well-known/`.

## Découverte {#discovery}

Lisez d’abord `/.well-known/oauth-authorization-server`, et récupérez-y l’adresse de chaque point de terminaison.

- `code_challenge_methods_supported` est toujours `["S256"]`.
- `response_types_supported` est toujours `["code"]`.
- `authorization_response_iss_parameter_supported` est `false`. La réponse contenue dans la redirection n’a pas de paramètre `iss` (RFC 9207).
- `registration_endpoint` n’existe que lorsque le Hub autorise l’[enregistrement dynamique](#dynamic-registration).

Le Hub répond `503` lorsqu’il ne connaît pas sa propre adresse. L’administrateur doit alors définir `public_url`.

## Enregistrement d’une application {#app-registration}

Chaque requête nécessite un `client_id`. Vous l’obtenez lorsque vous [enregistrez l’application](/docs/preferences/account/#register-your-own-app).

| Type | Secret | Usage |
| --- | --- | --- |
| Public (`none`) | Aucun. PKCE protège l’application. | Un programme que les utilisateurs installent, comme une commande ou une application de bureau |
| Confidential (`client_secret_basic` ou `client_secret_post`) | Le Hub l’affiche une seule fois, à l’enregistrement. | Un serveur que vous exploitez |

Une application Confidential s’authentifie à chaque appel à `/oauth/token`, `/oauth/device-authorization` et `/oauth/revoke`. Elle envoie le secret avec HTTP Basic, ou dans le champ `client_secret` du formulaire. Une application Public ne doit pas envoyer de secret. Le Hub refuse une telle requête.

### Adresses de redirection {#redirect-addresses}

Le Hub vérifie ces règles à l’enregistrement :

- 16 adresses au maximum, sans doublon.
- Chaque adresse est absolue, sans `#`, sans `*` et sans saut de ligne.
- `https://` pour chaque hôte, sauf sur l’ordinateur de l’utilisateur. Sur cet ordinateur, `http://127.0.0.1` et `http://localhost` sont également acceptées. Une adresse IPv6, comme `http://[::1]`, n’est pas acceptée.
- Une application peut aussi utiliser son propre schéma, comme `com.example.app:/callback`. Le schéma doit contenir un point, et l’adresse n’a pas d’hôte.

Lors de l’autorisation, l’adresse doit être identique à une adresse enregistrée. Il existe une exception (RFC 8252) : pour `127.0.0.1` et `localhost`, tous les ports sont acceptés. Enregistrez donc `http://127.0.0.1/callback`, et utilisez un port libre.

### Enregistrement dynamique {#dynamic-registration}

`POST /oauth/register` crée une application sans l’intervention d’un administrateur. Cette fonctionnalité est désactivée par défaut, et le Hub répond alors `403` `access_denied`. Une application créée par ce point de terminaison est visible par tout le monde et non vérifiée. Elle ne peut pas demander d’autorisation `admin:`, et elle ne peut pas utiliser le step-up tant qu’un administrateur ne l’a pas autorisé.

| Champ de la requête | Obligatoire | Valeur |
| --- | --- | --- |
| `client_name` | Oui | Le nom affiché sur la page de consentement, 128 octets au maximum. |
| `scope` | Oui | Les autorisations que l’application peut demander, séparées par des espaces. |
| `redirect_uris` | Avec `authorization_code` | Consultez la section [Adresses de redirection](#redirect-addresses). |
| `grant_types` | Non | Valeur par défaut : `["authorization_code", "refresh_token"]`. La troisième valeur est `urn:ietf:params:oauth:grant-type:device_code`. |
| `token_endpoint_auth_method` | Non | `none` (par défaut), `client_secret_basic` ou `client_secret_post`. |
| `client_uri` | Non | La page d’accueil de l’application, 512 octets au maximum. |

La réponse est `201`. Elle répète les valeurs acceptées et ajoute `client_id`, `client_id_issued_at` (horodatage Unix en secondes) et, pour une application Confidential, `client_secret`. Dans la réponse, `scope` répertorie aussi les autorisations que d’autres autorisations incluent.

## Code d’autorisation avec PKCE {#authorization-code-with-pkce}

1. Créez un `code_verifier` aléatoire de 43 à 128 caractères parmi `A-Z a-z 0-9 - . _ ~`, et une valeur `state` aléatoire.
2. Ouvrez cette adresse dans le navigateur de l’utilisateur :

   ```text
   https://hub.example.com/oauth/authorize
     ?client_id=<client-id>
     &response_type=code
     &redirect_uri=<registered address>
     &state=<state>
     &code_challenge=<BASE64URL(SHA256(code_verifier))>
     &code_challenge_method=S256
     &scope=<permissions, separated by spaces>
     &installation_name=<name of this computer>
   ```

3. L’utilisateur se connecte à son compte, confirme son identité si le Hub le demande, puis autorise ou refuse l’application. Le navigateur ouvre ensuite votre adresse de redirection :

   ```text
   <redirect_uri>?code=<code>&state=<state>
   <redirect_uri>?error=access_denied&error_description=...&state=<state>
   ```

4. Vérifiez que `state` est identique à votre valeur.
5. Échangez le code dans un délai de {{< duration authorization-code-ttl >}} :

   ```text
   POST /oauth/token

   grant_type=authorization_code
   client_id=<client-id>
   code=<code>
   code_verifier=<code_verifier>
   redirect_uri=<the same address as in step 2>
   ```

   Le Hub renvoie [la réponse contenant les jetons](#the-token-response).

Règles relatives aux paramètres :

- `state`, `code_challenge` et `code_challenge_method=S256` sont obligatoires.
- `scope` est facultatif. Sans ce paramètre, l’application demande tout ce que contient son enregistrement, sauf les autorisations `admin:` et `worker:setup`. Demandez celles-ci explicitement par leur nom.
- `installation_name` est facultatif et limité à 128 octets. L’utilisateur voit cette valeur dans **Preferences → Apps**.

Si le `client_id` ou le `redirect_uri` n’est pas valide, le Hub affiche une page d’erreur et n’effectue aucune redirection.

**Un code ne fonctionne qu’une seule fois.** Si quelqu’un envoie à nouveau un code déjà utilisé avec le code verifier correct, le Hub répond `invalid_grant` et invalide aussi les identifiants issus du premier échange. Ne répétez donc pas cette requête. Si la réponse est perdue, recommencez à l’étape 1.

## Autorisation d’appareil {#device-authorization}

Ce flux ne fonctionne que pour une application disponible sur tout le Hub. Le Hub répond `400` `invalid_client` pour une application privée. L’application doit disposer du type d’octroi (grant type) `urn:ietf:params:oauth:grant-type:device_code`.

1. Démarrez le flux :

   ```text
   POST /oauth/device-authorization

   client_id=<client-id>
   scope=<permissions, optional>
   installation_name=<name of this computer, optional>
   ```

   | Champ de la réponse | Valeur |
   | --- | --- |
   | `device_code` | Le secret pour les requêtes suivantes. Ne l’affichez pas. |
   | `user_code` | Le code destiné à l’utilisateur, comme `ABC-DEF`. |
   | `verification_uri` | La page sur laquelle l’utilisateur saisit le code. |
   | `verification_uri_complete` | La même page, avec le code déjà saisi. |
   | `expires_in` | `600` secondes. |
   | `interval` | `5` secondes. |

2. Affichez `verification_uri` et `user_code` à l’utilisateur.
3. Demandez le jeton toutes les `interval` secondes :

   ```text
   POST /oauth/token

   grant_type=urn:ietf:params:oauth:grant-type:device_code
   client_id=<client-id>
   device_code=<device_code>
   ```

Tant que l’application n’a pas reçu ses jetons, le Hub répond `400` avec l’un de ces codes :

| `error` | Que faire |
| --- | --- |
| `authorization_pending` | Continuez. |
| `slow_down` | Attendez 5 secondes de plus entre deux requêtes, et continuez. |
| `access_denied` | Arrêtez. L’utilisateur a refusé. |
| `expired_token` | Arrêtez. Personne n’a répondu dans un délai de {{< duration device-code-ttl >}}. |
| `invalid_grant` | Arrêtez, et recommencez depuis le début. Le code a déjà été utilisé, ou le Hub ne le connaît pas. Un redémarrage du Hub met aussi fin à toutes les demandes en cours. |

## La réponse contenant les jetons {#the-token-response}

```json
{
  "access_token": "lmx_a...",
  "token_type": "Bearer",
  "refresh_token": "lmx_a...",
  "expires_in": 3600,
  "refresh_expires_in": 7776000,
  "scope": "workspace:read worker:read",
  "token_id": "...",
  "user_id": "...",
  "username": "alice"
}
```

- `expires_in` et `refresh_expires_in` sont exprimés en secondes.
- `scope` répertorie ce que les identifiants permettent actuellement : les autorisations que l’utilisateur a accordées, limitées par l’enregistrement de l’application. Un administrateur peut restreindre à tout moment les autorisations de cet enregistrement.

Envoyez le jeton d’accès dans l’en-tête `Authorization: Bearer <access_token>`. Le Hub ne l’accepte ni dans l’adresse ni dans un formulaire.

## Actualiser un jeton {#refresh-a-token}

```text
POST /oauth/token

grant_type=refresh_token
client_id=<client-id>
refresh_token=<refresh_token>
scope=<optional, to give up permissions>
```

La réponse comporte les mêmes champs que la réponse contenant les jetons, mais sans `user_id` ni `username`. Conservez ces deux valeurs de la première réponse.

- **Chaque actualisation vous donne un nouveau jeton d’actualisation.** Enregistrez-le avant d’utiliser le nouveau jeton d’accès. L’ancien n’est plus valide.
- **Vous pouvez répéter une requête perdue.** Pendant 60 secondes, le même ancien jeton d’actualisation donne à nouveau les mêmes nouveaux jetons.
- **Après 60 secondes, l’envoi d’un ancien jeton d’actualisation ressemble à un vol.** Le Hub invalide alors les identifiants. N’utilisez donc jamais un même jeton d’actualisation sur deux ordinateurs.
- **`scope` ne peut que retirer des autorisations.** Pour obtenir davantage d’autorisations, recommencez la procédure d’autorisation.
- **Les identifiants ont une durée limitée.** Ils expirent après {{< duration refresh-token >}} sans actualisation, et au plus tard {{< duration absolute-cap >}} après l’accord de l’utilisateur. Le Hub répond alors `invalid_grant`.

## Décrire des identifiants {#describe-a-credential}

`GET /oauth/credential`, avec le jeton d’accès, indique à une application à quoi correspondent ses identifiants. Cette requête ne nécessite aucune autorisation.

| Champ | Valeur |
| --- | --- |
| `token_id`, `client_id` | Les identifiants, et l’application qui les détient. |
| `user_id` | Le compte. |
| `username` | Uniquement avec l’autorisation `account:read`. |
| `scope` | Les autorisations. |
| `expires_in` | Le nombre de secondes avant l’expiration du jeton d’accès. |

## Révoquer des identifiants {#revoke-a-credential}

```text
POST /oauth/revoke

token=<access or refresh token>
client_id=<client-id>
```

Le Hub invalide les identifiants : le jeton d’accès et le jeton d’actualisation cessent donc de fonctionner. Il répond `200` avec un corps vide. Il répond également `200` pour un jeton qu’il ne connaît pas, afin que personne ne puisse tester des jetons.

Il refuse la requête dans les cas suivants :

- `400` `invalid_request` : `token` est absent, ou `client_id` est absent pour une application Public.
- `400` `invalid_grant` : le jeton appartient à une autre application Public.
- `401` `invalid_client` : le secret est erroné ou absent, ou le jeton appartient à une autre application Confidential.

## Step-up {#step-up}

Une action sensible nécessite une [élévation de privilèges](/docs/security/authentication/#why-leapmux-asks-for-your-password-again) : l’utilisateur doit confirmer à nouveau son identité dans un navigateur. Sans élévation, l’API répond `400` avec le code `failed_precondition` et l’en-tête `Leapmux-Elevation-Required: 1`. Si l’[enregistrement autorise le step-up](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation), l’application peut demander l’élévation. L’application ne reçoit pas de nouveau jeton. Ses identifiants existants obtiennent ce droit pendant {{< duration elevation-window >}}, et chaque action sensible prolonge cette durée, jusqu’à {{< duration elevation-cap >}} au total.

Le step-up ne permet pas à une application d’effectuer [six actions d’administrateur](/docs/security/authentication/#elevation-on-the-command-line), comme la création d’un compte. Dans ce cas, la réponse ne contient pas cet en-tête.

La procédure dépend de la manière dont l’application a obtenu ses identifiants.

**Identifiants obtenus avec un code d’appareil ou auprès d’un administrateur :**

1. Envoyez `POST /oauth/step-up` avec le jeton d’accès dans l’en-tête `Authorization`. La réponse comporte les mêmes champs que l’[autorisation d’appareil](#device-authorization).
2. Affichez la page et le code à l’utilisateur.
3. Interrogez `/oauth/token` avec le code d’appareil jusqu’à ce que la réponse soit `{"elevated": true}`.
4. Répétez l’action.

**Identifiants obtenus avec un code d’autorisation :**

1. Ouvrez `/oauth/authorize` comme dans la section [Code d’autorisation avec PKCE](#authorization-code-with-pkce), sans `scope` et avec `step_up=token:<token_id>`.
2. Échangez le code auprès de `/oauth/token`. Envoyez aussi le jeton d’accès des identifiants dans l’en-tête `Authorization`. Ici, une application Confidential envoie son secret dans le formulaire.
3. La réponse est `{"elevated": true}`. Répétez l’action.

Réponses à un code de step-up envoyé à `/oauth/token` :

| Réponse | Signification |
| --- | --- |
| `401` `invalid_token` | Le jeton d’accès est absent ou non valide. Le code reste valable : vous pouvez donc réessayer. |
| `400` `invalid_grant` | Le jeton d’accès appartient à d’autres identifiants, ou les identifiants ne sont plus valides. |

Réponses de `/oauth/step-up` :

| Réponse | Signification |
| --- | --- |
| `401` `invalid_token` | Le jeton d’accès est absent ou erroné, ou il n’est plus valide. |
| `403` `unauthorized_client` | L’application n’a pas le droit d’utiliser le step-up. |
| `400` `browser_step_up_required` | Les identifiants proviennent d’un code d’autorisation. Utilisez la deuxième procédure. |
| `400` `unsupported_credential` | Les identifiants qu’un Worker conserve pour ses onglets ne peuvent pas obtenir d’élévation. |

LeapMux Desktop utilise la même procédure pour sa session, avec `step_up=session:<session_id>`. Son code d’authentification donne un cookie de session et `{"signed_in": true}` au lieu de jetons.

## Erreurs {#errors}

La plupart des erreurs sont au format JSON, conformément à la RFC 6749 :

```json
{ "error": "invalid_grant", "error_description": "code expired or already consumed" }
```

| Statut | Corps | Cas |
| --- | --- | --- |
| `400` | JSON avec `invalid_request`, `invalid_grant`, `invalid_scope`, `unauthorized_client`, `unsupported_grant_type`, ou un code des tableaux ci-dessus | La requête n’est pas possible sous cette forme. |
| `400` | JSON avec `invalid_client_metadata` ou `invalid_redirect_uri` | `/oauth/register` refuse un champ. |
| `400` | Texte | Le formulaire est mal formé, ou le code saisi sur `/oauth/device` est inconnu. |
| `401` | JSON avec `invalid_client` ou `invalid_token`, et l’en-tête `WWW-Authenticate` | L’application ou le jeton d’accès n’est pas accepté. |
| `401` | Texte, `not authenticated` | Un `POST` vers `/oauth/consent` ou `/oauth/device` sans authentification. |
| `403` | JSON avec `access_denied` ou `unauthorized_client` | L’enregistrement est désactivé, ou l’application n’a pas le droit d’utiliser le step-up. |
| `403` | Page ou texte | L’utilisateur doit d’abord confirmer son identité, ou n’a pas le droit d’accorder une autorisation `admin:`. |
| `405` | Texte, `method not allowed` | Méthode HTTP incorrecte. |
| `413` | JSON avec `invalid_client_metadata` | L’enregistrement dépasse 16 Kio. |
| `429` | JSON avec `slow_down` | Trop de requêtes depuis une même adresse IP. Le Hub en autorise 600 en 10 minutes pour l’ensemble des points de terminaison `/oauth/` qui ne nécessitent pas d’authentification dans un navigateur. |
| `500` | Texte, `internal server error` | Une défaillance interne du Hub. Réessayez. |
| `503` | JSON avec `server_error` | Le Hub ne connaît pas sa propre adresse. |

Les erreurs de `/oauth/authorize` sont envoyées à votre adresse de redirection dans les paramètres `error` et `error_description`, sauf en cas de `client_id` ou de `redirect_uri` erroné. Outre les codes ci-dessus, `error` peut être `access_denied` ou `unsupported_response_type`.

## Pages associées {#related}

- La page [Créer une application qui utilise LeapMux](/docs/guides/build-an-app/) utilise ces requêtes du début à la fin.
- La page [Autorisation des applications](/docs/self-hosting/app-authorization/) répertorie toutes les autorisations.
- La page [Mettre fin à un accès](/docs/security/end-access/) explique comment un utilisateur met fin à l’accès de votre application.
