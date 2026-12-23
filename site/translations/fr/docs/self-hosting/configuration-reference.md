---
title: "Référence de configuration"
description: "Toutes les clés, options et variables d’environnement du Hub et du Worker, les paramètres du Hub et leurs limites, les contrôles d’état et les métriques."
type: docs
weight: 14
llms_full: false
source_blob: 4e336c32b5f5b659c239b4d653d3dfdcd0e3b7eb
---

Cette page répertorie toutes les options du Hub et du Worker de LeapMux, avec leur valeur par défaut et leurs limites. La page [Configuration](/docs/self-hosting/configuration/) explique où définir une option et quelle valeur l’emporte.

Un script peut lire les mêmes tableaux au format JSON depuis [`/config-reference.json`](/config-reference.json).

{{< table-filter placeholder="Filtrer par clé, option ou métrique..." >}}

## Lire les tableaux {#how-to-read-the-tables}

- **Clé de configuration :** la clé dans le fichier de configuration YAML. Une clé qui contient un point est imbriquée : `storage.type` correspond donc à `type` sous `storage`.
- **Option de la CLI :** l’option de [`leapmux daemon <mode> start`](/docs/reference/commands/daemon/).
- **Variable d’environnement :** la clé en majuscules, avec un préfixe. Pour `hub`, `solo` et `dev`, le préfixe est `LEAPMUX_HUB_` : `log_level` devient donc `LEAPMUX_HUB_LOG_LEVEL`. Pour un Worker, le préfixe est `LEAPMUX_WORKER_`. Une clé qui contient un point n’a pas de variable d’environnement. `LEAPMUX_HUB_LISTEN` accepte plusieurs adresses séparées par des virgules.

### Durées {#durations}

Une clé comme `agent_startup_timeout` accepte un nombre suivi d’une unité : `30s`, `1h30m` ou `2d12h`. Les unités sont `ns`, `us`, `ms`, `s`, `m`, `h`, `d` et `w`. Un nombre sans unité est un nombre de secondes.

Les paramètres de la base de données du Hub, comme `timeouts`, acceptent un simple nombre de secondes.

## Configuration du Hub {#hub-configuration}

Les modes `hub`, `solo` et `dev` lisent ces options.

### Options du serveur {#server-options}

| Clé de configuration | Option de la CLI | Valeur par défaut | Signification |
| --- | --- | --- | --- |
| `listen` | `--listen` (répétable) | `:4327`, ou `127.0.0.1:4327` en mode `solo` | Les adresses sur lesquelles le Hub écoute. Consultez la section [Adresses d’écoute](/docs/self-hosting/configuration/#listen-addresses). |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/<mode>` | Le répertoire de la base de données, des clés et des verrous. |
| `encryption_key_path` | `--encryption-key-path` (`hub` uniquement) | `{data_dir}/encryption.key` | Le fichier qui contient les clés de chiffrement et le pepper des jetons. Utilisez un chemin absolu. |
| `log_level` | `--log-level` | `info` | `debug`, `info`, `warn` ou `error`. |
| `dev_frontend` | `--dev-frontend` | *(vide)* | L’URL d’un serveur de développement du Frontend. Uniquement pour le développement de LeapMux lui-même. |

- **Chemins relatifs :** un chemin `data_dir` relatif part du répertoire du fichier de configuration. LeapMux utilise `encryption_key_path` et `storage.sqlite.path` exactement tels que vous les écrivez. Il n’y remplace pas `~` : écrivez donc toujours un chemin absolu.
- **`solo` et `dev` :** le Hub utilise `<data_dir>/hub/`, et son Worker utilise `<data_dir>/worker/`. La base de données est donc `<data_dir>/hub/hub.db`, et le fichier de clés est `<data_dir>/hub/encryption.key`.
- **`encryption_key_path` en mode `solo` et `dev` :** définissez cette clé dans le fichier de configuration ou au moyen de `LEAPMUX_HUB_ENCRYPTION_KEY_PATH`.

### Le Worker des modes `solo` et `dev` {#the-worker-of-solo-and-dev}

En mode `solo` et `dev`, le Hub exécute un Worker dans le même processus. Ce Worker n’a pas de fichier de configuration propre. Ses options se définissent dans `solo.yaml` ou `dev.yaml`, sur la ligne de commande de `leapmux daemon solo start`, ou dans des variables d’environnement qui portent le préfixe `LEAPMUX_HUB_`.

La colonne « En mode solo et dev » des [tableaux du Worker](#worker-configuration) indique quelles options ce Worker accepte. Le mode `hub` n’exécute aucun Worker. Il refuse ces options de ligne de commande et ignore ces clés dans `hub.yaml`.

### Paramètres du Hub {#hub-settings}

Ces paramètres se trouvent dans la base de données du Hub. Modifiez-les dans **Preferences → Administration** ou avec [`leapmux admin settings`](/docs/self-hosting/admin-cli/) :

```bash
leapmux admin settings set session_duration_seconds 86400
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

Un paramètre composé de champs accepte un document JSON. Chaque champ que vous omettez conserve sa valeur.

Chaque modification s’applique immédiatement, sauf celle de `max_message_size_bytes` ou de `queue_budget`. Ces deux paramètres s’appliquent après un redémarrage du Hub. La commande `leapmux` désigne ces deux groupes par `hot` et `restart`.

| Clé du paramètre | Valeur | Valeur par défaut | Règles |
| --- | --- | --- | --- |
| `public_url` | Chaîne | *(vide)* | L’adresse que les utilisateurs ouvrent, par exemple `https://hub.example.com`. Uniquement le schéma, l’hôte et le port, sans chemin ni barre oblique finale. |
| `secure_cookies` | Booléen | `false` | Utilise des cookies `__Host-`, qu’un navigateur accepte uniquement via HTTPS. |
| `trusted_proxy_ranges` | Liste de chaînes | `[]` | Au maximum 32 entrées. Consultez la section [Proxys inverses de confiance](/docs/self-hosting/configuration/#trusted-reverse-proxies). |
| `extra_listen_addresses` | `{"addresses": [...]}` | *(vide)* | `solo` uniquement. Au maximum 8 adresses avec un port, comme `192.168.1.20:4327`, ou `*:4327` pour toutes les interfaces. Aucun nom d’hôte. |
| `signup_enabled` | Booléen | `false`, mais `true` en mode `dev` | Permet à toute personne qui peut accéder au Hub de créer un compte. |
| `session_duration_seconds` | Entier | `604800` (7 jours) | La session d’un utilisateur prend fin après cette durée d’inactivité. De `300` à `315360000` (10 ans). |
| `open_app_registration` | Booléen | `false` | Permet à tout appelant d’enregistrer une application OAuth. Consultez la page [Autorisation des applications](/docs/self-hosting/app-authorization/). |

- **Lorsque vous activez `secure_cookies` :** tous les utilisateurs déjà connectés à leur compte doivent se connecter à nouveau, sauf ceux dont le proxy de confiance indiquait déjà `https`. Lorsque vous désactivez ce paramètre, tout le monde reste connecté.
- **Lorsque vous ajoutez une entrée à `trusted_proxy_ranges` :** tant que `secure_cookies` a la valeur `false`, tous les utilisateurs qui accèdent à LeapMux par ce proxy doivent se connecter à nouveau, si le proxy indique `https`. Lorsque vous supprimez une entrée, tout le monde reste connecté.
- **Sans `public_url` :** le Hub crée ses liens à partir de la première adresse TCP de `listen`. Pour `:4327`, `0.0.0.0:4327` et `[::]:4327`, l’hôte est `localhost`. Le schéma est `https` lorsque `secure_cookies` a la valeur `true`, ou lorsqu’un proxy de confiance indique `https` pour la requête.
- **En mode `solo` :** les paramètres `signup_enabled`, `smtp`, `mail_limits`, `captcha.*`, `rate_limit.elevation` et `rate_limit.email_change` n’existent pas, car il n’y a qu’un seul compte et aucun e-mail.

### Paramètres des e-mails {#email-settings}

| Clé du paramètre | Champ | Valeur par défaut | Règles |
| --- | --- | --- | --- |
| `smtp` | `host` | *(vide)* | Le nom du serveur de messagerie. |
| `smtp` | `port` | `587` | De `1` à `65535`. |
| `smtp` | `from_address` | *(vide)* | L’expéditeur de chaque e-mail. |
| `smtp` | `username` | *(vide)* | |
| `smtp` | `password` | *(vide)* | Un secret. |
| `smtp` | `tls_mode` | `starttls` | `starttls`, `implicit` (port 465) ou `none`. |
| `mail_limits` | `failure_cooldown_seconds` | `10` | De `0` à `60`. Après l’échec d’un e-mail, le compte attend cette durée avant le suivant. |
| `mail_limits` | `recipient_max` | `10` | De `0` à `1000` e-mails vers une même adresse pendant la période. `0` désigne l’absence de limite. |
| `mail_limits` | `recipient_window_seconds` | `3600` | De `60` à `86400`. |

- **L’envoi d’e-mails est actif lorsque `host` et `from_address` ont tous deux une valeur.** Dès lors, chaque utilisateur qui n’est pas administrateur doit vérifier une adresse e-mail. Cela inclut les utilisateurs déjà inscrits.
- **Définissez le mot de passe avec `set-secret` :** `leapmux admin settings set-secret smtp '{"password": "<password>"}'`. Le Hub chiffre les secrets, et aucune commande ne les affiche de nouveau.
- **`tls_mode: none` avec un nom d’utilisateur** fonctionne uniquement pour un serveur de messagerie situé sur `localhost`. Pour tout autre serveur, le Hub refuse cette combinaison, car le mot de passe traverserait le réseau sans chiffrement.
- **`recipient_max`** compte `alice+a@example.com` et `alice+b@example.com` comme une seule adresse.

### Limites et délais {#limits-and-timeouts}

| Clé du paramètre | Champ | Valeur par défaut | Règles |
| --- | --- | --- | --- |
| `timeouts` | `api_seconds` | `10` | De `1` à `86400`. La durée maximale d’une requête à l’API. |
| `timeouts` | `agent_startup_seconds` | `300` | De `1` à `86400`. La durée maximale du démarrage d’un agent. |
| `limits` | `max_connections_per_user` | `32` | `0` désigne l’absence de limite, sinon au minimum `4`. |
| `limits` | `max_workers_per_user` | `64` | `0` désigne l’absence de limite. |
| `max_message_size_bytes` | | `16777216` (16 Mio) | De `65519` à `67108864` (64 Mio). S’applique après un redémarrage. |
| `queue_budget` | `relay_bytes` | `0` | `0` pour une valeur automatique, ou de 4 Mio à 8 Gio. S’applique après un redémarrage. |
| `queue_budget` | `worker_bytes` | `0` | `0` pour une valeur automatique, ou de 4 Mio à 8 Gio. S’applique après un redémarrage. |
| `queue_budget` | `userevents_bytes` | `0` | `0` pour une valeur automatique, ou d’environ 32 Mio à 8 Gio. S’applique après un redémarrage. |

`agent_startup_seconds` s’applique uniquement au Worker des modes `solo` et `dev`, à partir du prochain démarrage de ce Worker. Un Worker autonome utilise sa propre option `agent_startup_timeout`.

La section [Limites par utilisateur](/docs/self-hosting/configuration/#limits-for-each-user) explique ce qu’est une connexion.

### Mémoire pour les connexions lentes {#memory-for-slow-connections}

Le Hub conserve des données en mémoire pendant qu’un client les lit lentement. Le paramètre `queue_budget` attribue à chaque type de connexion sa propre quantité de mémoire, afin qu’un type ne puisse pas en bloquer un autre. Avec la valeur `0`, cette quantité est une part de la mémoire que le Hub peut utiliser :

| Champ | Connexions | Part pour `0` | Lorsque la mémoire est pleine |
| --- | --- | --- | --- |
| `relay_bytes` | Application web et application de bureau | 12,5 % | Le Hub ferme le canal qui a le plus de données en attente. Le client l’ouvre à nouveau. |
| `worker_bytes` | Workers | 6,25 % | Le Hub ferme le canal qui a le plus de données en attente. Le client l’ouvre à nouveau. |
| `userevents_bytes` | Mises à jour en direct des espaces de travail et des onglets | 6,25 % | Le Hub ferme la connexion qui ne peut pas recevoir la mise à jour. Le client se connecte à nouveau et obtient l’état complet. |

Chaque part est de 8 Gio au maximum. Pour déterminer sa mémoire, le Hub prend la variable `GOMEMLIMIT`, sinon la limite de son conteneur, sinon la mémoire de la machine. Il écrit ces quantités dans son journal à chaque démarrage.

Ne modifiez une valeur que si une [métrique](#outbound-queue-pool-metrics) vous en donne une raison :

- **`leapmux_sendq_pool_overcommits_total` augmente régulièrement :** il y a trop de connexions pour la mémoire disponible. Augmentez la valeur de ce pool.
- **`leapmux_sendq_lane_sheds_total` augmente régulièrement :** un programme produit sa sortie plus vite qu’un client ne peut la lire, par exemple un terminal qui affiche un fichier volumineux. Augmenter la mémoire n’améliore la situation que temporairement.

```bash
leapmux admin settings set queue_budget '{"relay_bytes": 1073741824}'
leapmux daemon hub restart
```

Un compte qui possède un très grand nombre d’espaces de travail et d’onglets peut avoir un état trop volumineux pour être envoyé. La limite est de 16 Mio, et aucun paramètre ne la modifie. Le Hub refuse alors la connexion. Fermez des onglets et supprimez des espaces de travail de ce compte.

### Limitations de débit {#rate-limits}

Modifiez une limitation de débit avec `leapmux admin rate-limit set <operation>`, par exemple `leapmux admin rate-limit set elevation --max-attempts 5 --window 900`.

| Clé du paramètre | Éléments comptés | Comptage par | Valeur par défaut |
| --- | --- | --- | --- |
| `rate_limit.login_anonymous` | Authentifications avec un mot de passe erroné | Adresse du client | 10 en 15 minutes |
| `rate_limit.elevation` | Échecs de confirmation d’identité avant une modification sensible | Utilisateur | 5 en 15 minutes |
| `rate_limit.email_change` | Requêtes qui envoient un e-mail à une nouvelle adresse | Utilisateur | 6 en 15 minutes |
| `rate_limit.oauth_anonymous` | Requêtes aux points de terminaison OAuth sans authentification | Adresse du client | 600 en 10 minutes |
| `rate_limit.solo_password_setup` | Tentatives de définition du premier mot de passe (`solo` uniquement) | Adresse du client | 10 en 15 minutes |

Chacun de ces paramètres comporte les champs `enabled` (`true` ou `false`), `max_attempts` (de `1` à `1000`) et `window_seconds` (de `60` à `86400`). Un mot de passe correct remet à zéro le compteur de `rate_limit.login_anonymous`.

Derrière un proxy, tous les utilisateurs ont l’adresse du proxy tant que vous n’avez pas défini `trusted_proxy_ranges`. Ils partagent alors une même limite.

### Paramètres du captcha {#captcha-settings}

Un captcha protège l’authentification, l’inscription et la récupération d’un compte contre les scripts. Modifiez-le avec [`leapmux admin captcha`](/docs/self-hosting/admin-cli/) ou dans **Preferences → Administration**.

| Clé du paramètre | Champ | Valeur par défaut | Règles |
| --- | --- | --- | --- |
| `captcha.enabled` | | `true` | |
| `captcha.selected` | | `altcha` | `altcha`, `recaptcha_v3` ou `turnstile`. |
| `captcha.altcha` | `algorithm` | `PBKDF2/SHA-256` | `PBKDF2/SHA-256`, `PBKDF2/SHA-384`, `PBKDF2/SHA-512`, `SHA-256`, `SHA-384`, `SHA-512`, `SCRYPT` ou `ARGON2ID`. |
| `captcha.altcha` | `cost` | `10000` | Au maximum `1000000`. Les limites dépendent de l’algorithme. |
| `captcha.altcha` | `memory_cost` | `0` | Pour `SCRYPT` et `ARGON2ID` uniquement. |
| `captcha.altcha` | `parallelism` | `0` | Au maximum `8`. Pour `SCRYPT` et `ARGON2ID` uniquement. |
| `captcha.altcha` | `challenge_expiry_seconds` | `1200` | De `60` à `86400`. |
| `captcha.altcha` | `hmac_key` | *(vide)* | Un secret. Le Hub crée lui-même cette clé et s’en sert pour signer chaque captcha : ne la définissez donc pas. |
| `captcha.recaptcha_v3` | `site_key` | *(vide)* | |
| `captcha.recaptcha_v3` | `secret_key` | *(vide)* | Un secret. |
| `captcha.recaptcha_v3` | `min_score` | `0.5` | Supérieur à `0`, et au maximum `1`. |
| `captcha.turnstile` | `site_key` | *(vide)* | |
| `captcha.turnstile` | `secret_key` | *(vide)* | Un secret. |

- **ALTCHA** fait partie de LeapMux et ne contacte aucun autre serveur. Il nécessite une page en HTTPS. Le Hub ne l’utilise donc que lorsque `public_url` est une adresse HTTPS accessible depuis d’autres machines, ou lorsque `public_url` est vide et que `secure_cookies` a la valeur `true`. Dans tous les autres cas, le Hub accepte une authentification sans captcha et écrit un avertissement dans son journal.
- **reCAPTCHA v3 et Turnstile** nécessitent une clé de site et un secret avant que vous puissiez les sélectionner. Le Hub interroge Google ou Cloudflare à chaque tentative, avant d’appliquer la limitation de débit. Un script qui effectue de nombreuses tentatives peut donc épuiser votre quota auprès de ce service.

## Configuration du Worker {#worker-configuration}

Les trois premières colonnes s’appliquent à un Worker autonome (`leapmux daemon worker`). La colonne « En mode solo et dev » indique si le [Worker des modes `solo` et `dev`](#the-worker-of-solo-and-dev) accepte la même option, ou ce qu’il faut utiliser à la place.

L’adresse du Hub n’est pas une option. `leapmux daemon worker register` l’enregistre. Consultez la section [Adresses pour `--hub`](/docs/self-hosting/managing-workers/#addresses-for---hub).

### Options du Worker {#worker-options}

| Clé de configuration | Option de la CLI | Valeur par défaut | En mode solo et dev | Signification |
| --- | --- | --- | --- | --- |
| `name` | `--name` | Le nom d’hôte | Non | Le nom affiché dans la liste **Workers**, tant que le Worker n’a pas de nom enregistré. |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/worker` | Option du serveur | Le répertoire des identifiants, de la base de données et des verrous. |
| `log_level` | `--log-level` | `info` | Option du serveur | `debug`, `info`, `warn` ou `error`. |
| `use_login_shell` | `--use-login-shell` | `true` | Oui | Démarre chaque agent dans votre shell de connexion, afin qu’il reçoive l’environnement de ce shell. |
| `ssh_enabled` | `--ssh-enabled` | `true` | Toujours activé | Permet aux utilisateurs de se connecter à d’autres machines [par l’intermédiaire de ce Worker via SSH](/docs/self-hosting/managing-workers/#control-ssh-connections). |
| `encryption_mode` | `--encryption-mode` | `post-quantum` | Oui | Le mode du [chiffrement de bout en bout](/docs/security/cryptography/). Il n’existe qu’un seul mode. |

`register --name` et un changement de nom dans l’application enregistrent un nom. Le Worker ignore alors `name`, `--name` et `LEAPMUX_WORKER_NAME`.

### Options du navigateur {#browser-options}

Ces options contrôlent le navigateur des onglets de navigateur. La page [Navigateur sur un Worker](/docs/self-hosting/worker-browser/) les explique.

| Clé de configuration | Option de la CLI | Valeur par défaut | En mode solo et dev | Signification |
| --- | --- | --- | --- | --- |
| `browser_enabled` | `--browser-enabled` | `true` | Oui | Autorise les onglets de navigateur sur ce Worker. |
| `browser_executable` | `--browser-executable` | *(vide)* | Oui | Le navigateur à exécuter. Sans valeur, le Worker exécute sa propre copie de Chrome for Testing. |
| `browser_download` | `--browser-download` | `true` | Oui | Télécharge Chrome for Testing lorsque le Worker n’en possède pas encore de copie. |
| `browser_idle_timeout` | `--browser-idle-timeout` | `15m` | Oui, sauf `0` | Arrête le navigateur lorsque personne n’utilise d’onglet de navigateur pendant cette durée. `0` désigne la valeur par défaut. |
| `browser_max_sessions` | `--browser-max-sessions` | `16` | Oui | Le nombre maximal d’onglets de navigateur. Un onglet compte à partir de sa première utilisation après un démarrage du Worker et jusqu’à sa fermeture, même lorsque son navigateur s’est arrêté. `0` signifie 16. |
| `browser_no_sandbox` | `--browser-no-sandbox` | `false` | Oui | Exécute le navigateur sans sa sandbox. Une page malveillante peut alors exécuter des commandes avec le compte du Worker. |
| `browser_window` | `--browser-window` | `auto` | Oui | Propose une fenêtre pour chaque page sur l’écran d’un Mac : `auto`, `on` ou `off`. `auto` signifie `on` en mode `solo` et `dev`, et `off` pour un Worker autonome. |

### Options de délai et de limite {#timeout-and-limit-options}

| Clé de configuration | Option de la CLI | Valeur par défaut | En mode solo et dev | Signification |
| --- | --- | --- | --- | --- |
| `agent_startup_timeout` | `--agent-startup-timeout` | `5m` | Paramètre `timeouts` du Hub | La durée maximale du démarrage d’un agent. `0` désigne la valeur par défaut. |
| `api_timeout` | `--api-timeout` | `10s` | Paramètre `timeouts` du Hub | Le délai d’attente maximal pour la réponse d’un agent à une requête. `0` désigne la valeur par défaut. |
| `agent_startup_concurrency` | `--agent-startup-concurrency` | `0` | Oui | Le nombre d’agents qui démarrent en même temps après un redémarrage du Worker. `0` signifie 4, ou le nombre de processeurs s’il est inférieur. |
| `max_message_size` | `--max-message-size` | `0` | Paramètre `max_message_size_bytes` du Hub | La taille maximale d’un message en octets, de `65519` à `67108864`. `0` signifie 16 Mio. La plus petite des deux valeurs, celle du Hub ou celle du Worker, s’applique. |
| `max_incomplete_chunked` | `--max-incomplete-chunked` | `0` | Oui | Le nombre de messages volumineux qu’un canal peut recevoir en même temps, chacun en plusieurs parties. `0` signifie 4. Le Hub n’en envoie qu’un à la fois : vous n’avez donc pas besoin de modifier cette option. |

### Options SQLite du Worker {#worker-sqlite-options}

Un Worker conserve les conversations et la sortie des terminaux dans `<data_dir>/worker.db`. En mode `solo` et `dev`, le Hub et son Worker utilisent tous deux les options `storage.sqlite.*`.

| Clé de configuration | Option de la CLI | Valeur par défaut | En mode solo et dev | Signification |
| --- | --- | --- | --- | --- |
| `db_max_conns` | `--db-max-conns` | `4` | `storage.sqlite.max_conns` | Le nombre maximal de connexions ouvertes à la base de données. |
| `db_cache_size` | `--db-cache-size` | `0` | `storage.sqlite.cache_size` | Le cache de pages de SQLite. Une valeur positive est un nombre de pages. Une valeur négative est exprimée en Kio : `-65536` correspond donc à 64 Mio. `0` désigne la valeur par défaut de SQLite. |
| `db_mmap_size` | `--db-mmap-size` | `0` | `storage.sqlite.mmap_size` | Les E/S mappées en mémoire de SQLite, en octets. `0` les désactive. |

## Moteurs de stockage {#storage-backends}

Ces options sélectionnent et ajustent la base de données du Hub. La section [Choisir une base de données](/docs/self-hosting/configuration/#choose-a-database) compare les moteurs.

- **En mode `hub` :** chaque clé possède une option de ligne de commande. Remplacez chaque point et chaque tiret bas par un trait d’union : `storage.postgres.max_conns` devient `--storage-postgres-max-conns`.
- **En mode `solo` et `dev` :** seules les options `--storage-sqlite-max-conns`, `--storage-sqlite-cache-size` et `--storage-sqlite-mmap-size` existent. Définissez toutes les autres clés dans le fichier de configuration.
- **Variables d’environnement :** aucune. LeapMux ignore une variable telle que `LEAPMUX_HUB_STORAGE_TYPE`.

### Moteur {#backend}

| Clé de configuration | Option de la CLI | Valeur par défaut | Signification |
| --- | --- | --- | --- |
| `storage.type` | `--storage-type` | `sqlite` | `sqlite`, `postgres`, `mysql`, `cockroachdb`, `yugabytedb` ou `tidb`. |

### SQLite (par défaut) {#sqlite-default}

| Clé de configuration | Option de la CLI | Valeur par défaut | Signification |
| --- | --- | --- | --- |
| `storage.sqlite.path` | `--storage-sqlite-path` | `{data_dir}/hub.db` | Le fichier de la base de données. Utilisez un chemin absolu. |
| `storage.sqlite.max_conns` | `--storage-sqlite-max-conns` | `4` | Le nombre maximal de connexions ouvertes. |
| `storage.sqlite.cache_size` | `--storage-sqlite-cache-size` | `0` | Le cache de pages. Une valeur positive est un nombre de pages, et une valeur négative est exprimée en Kio. `0` désigne la valeur par défaut de SQLite, environ 2 Mio. |
| `storage.sqlite.mmap_size` | `--storage-sqlite-mmap-size` | `0` | Les E/S mappées en mémoire, en octets. `0` les désactive. |

Tant que le Hub est en cours d’exécution, les fichiers `hub.db-wal` et `hub.db-shm`, situés à côté de la base de données, en font partie. Consultez la page [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/) avant de copier une base de données.

### PostgreSQL, CockroachDB et YugabyteDB {#postgresql-cockroachdb-and-yugabytedb}

Dans les clés et les options, `<name>` est `postgres`, `cockroachdb` ou `yugabytedb`.

| Clé de configuration (`storage.<name>.*`) | Valeur par défaut | Signification |
| --- | --- | --- |
| `dsn` | *(obligatoire)* | L’adresse de la base de données, par exemple `postgres://user:pass@host:5432/db?sslmode=require`. |
| `max_conns` | `25` | Le nombre maximal de connexions ouvertes. |
| `min_conns` | `5` | Le nombre de connexions qui restent ouvertes sans être utilisées. |
| `conn_max_lifetime` | `1h` | La durée de vie maximale d’une connexion. |
| `max_conn_idle_time` | `5m` | La durée maximale pendant laquelle une connexion reste ouverte sans être utilisée. |
| `health_check_period` | `30s` | L’intervalle entre deux vérifications des connexions. |

Pour les trois durées, `0` désigne la valeur par défaut du pilote de base de données.

### MySQL et TiDB {#mysql-and-tidb}

Dans les clés et les options, `<name>` est `mysql` ou `tidb`.

| Clé de configuration (`storage.<name>.*`) | Valeur par défaut | Signification |
| --- | --- | --- |
| `dsn` | *(obligatoire)* | L’adresse de la base de données, par exemple `leapmux:secret@tcp(db.internal:3306)/leapmux?tls=true`. |
| `max_conns` | `25` | Le nombre maximal de connexions ouvertes. |
| `max_idle_conns` | `5` | Le nombre maximal de connexions qui restent ouvertes sans être utilisées. |
| `conn_max_lifetime` | `1h` | La durée de vie maximale d’une connexion. |
| `conn_max_idle_time` | `5m` | La durée maximale pendant laquelle une connexion reste ouverte sans être utilisée. |

Pour les deux durées, `0` désigne la valeur par défaut du pilote de base de données. LeapMux définit lui-même `parseTime` et le fuseau horaire UTC : ne les indiquez donc pas dans l’adresse.

**TiDB** ignore les contraintes `CHECK` et les clés étrangères tant que les variables globales `tidb_enable_check_constraint` et `tidb_enable_foreign_key` n’ont pas la valeur `ON`. Le Hub active les deux lorsqu’il se connecte, ce qui nécessite le privilège `SYSTEM_VARIABLES_ADMIN`. Sans ce privilège, le Hub démarre, mais il écrit l’erreur `TiDB does not enforce part of the schema` dans son journal. Dans ce cas, définissez vous-même les deux variables sur le serveur.

## Points de terminaison de contrôle d’état {#health-endpoints}

Le Hub répond aux requêtes `GET` et `HEAD` vers ces chemins sans authentification.

| Chemin | Réponse | Usage |
| --- | --- | --- |
| `/livez` | `200` tant que le processus est en cours d’exécution, y compris pendant un démarrage et un arrêt. | Une sonde de vivacité (« liveness probe ») |
| `/readyz` | `200` lorsque le Hub peut servir les utilisateurs. `503` pendant un démarrage, pendant un arrêt, et lorsque la base de données ne répond pas dans un délai de 2 secondes. | Une sonde de disponibilité (« readiness probe »), un répartiteur de charge ou un contrôle de disponibilité |
| `/version` | La version et le build du Hub, au format JSON. | Une vérification après une mise à niveau |

Les [exemples de proxy](/docs/self-hosting/reverse-proxy/) exposent aussi ces chemins sur Internet. Ceux-ci ne montrent que l’état et la version du Hub.

## Métriques Prometheus {#prometheus-metrics}

Le Hub publie ses métriques à l’adresse `/metrics`. Ce chemin ne nécessite aucune authentification, et vous ne pouvez pas le désactiver. Consultez-le sur la machine du Hub depuis `http://127.0.0.1:4327/metrics`, et bloquez-le dans votre [proxy inverse](/docs/self-hosting/reverse-proxy/). Un Worker autonome ne publie aucune métrique.

### Métriques HTTP et RPC {#http-and-rpc-metrics}

| Métrique | Type | Labels | Signification |
| --- | --- | --- | --- |
| `leapmux_http_requests_total` | Compteur | `method`, `path`, `status` | Nombre total de requêtes HTTP traitées. |
| `leapmux_http_request_duration_seconds` | Histogramme | `method`, `path` | La durée d’une requête HTTP. |
| `leapmux_rpc_requests_total` | Compteur | `service`, `method`, `code` | Nombre total d’appels d’API traités. |
| `leapmux_rpc_request_duration_seconds` | Histogramme | `service`, `method` | La durée d’un appel d’API. |

Le label `path` ne contient le chemin réel que pour les appels d’API (`/leapmux.v1.…`), `/metrics`, `/livez` et `/readyz`. Pour tout autre chemin, comme `/ws/channel` ou un fichier de l’application web, sa valeur est `/static`.

### Métriques d’exécution et d’activité WebSocket {#runtime-and-websocket-activity-metrics}

| Métrique | Type | Labels | Signification |
| --- | --- | --- | --- |
| `leapmux_active_workers` | Jauge | — | Les Workers actuellement connectés. |
| `leapmux_captcha_verifications_total` | Compteur | `provider`, `result` | Les captchas vérifiés. `provider` a la valeur `unknown` lorsque le Hub n’a pas pu lire ses paramètres. |
| `leapmux_active_agents` | Jauge | — | Toujours 0 dans cette version. |
| `leapmux_active_terminals` | Jauge | — | Toujours 0 dans cette version. |
| `leapmux_ws_connections_active` | Jauge | — | Toujours 0 dans cette version. Utilisez `leapmux_sendq_pool_members`. |
| `leapmux_ws_messages_total` | Compteur | — | Toujours 0 dans cette version. |

### Métriques de synchronisation des événements utilisateur {#user-event-sync-metrics}

Chaque fenêtre ouverte de l’application web dispose d’une connexion pour les événements utilisateur. Le Hub y envoie d’abord un instantané du compte, puis chaque modification.

| Métrique | Type | Labels | Signification |
| --- | --- | --- | --- |
| `leapmux_userevents_subscribe_total` | Compteur | `mode`, `reason` | Les tentatives d’ouverture d’une telle connexion. |
| `leapmux_userevents_subscribe_duration_seconds` | Histogramme | `mode` | Le temps nécessaire pour créer l’instantané. |
| `leapmux_userevents_frames_dropped_total` | Compteur | `phase`, `bound` | Les messages qu’une connexion n’a pas pu recevoir. Le Hub ferme cette connexion, et le client se connecte à nouveau. |

Les labels ont les valeurs suivantes :

- **`mode` et `reason` :**
  - `initial` et `ok` : le Hub a envoyé l’instantané.
  - `initial` et `error` : la création de l’instantané a échoué.
  - `lightweight` et `no_state` : le client n’a pas demandé d’instantané.
  - `invalid` et `invalid` : le Hub a refusé la tentative avant de créer un instantané.
- **`phase` :** `bootstrap` pour l’instantané, et `live` pour une modification ultérieure.
- **`bound` :** la limite qui a arrêté le message :
  - `frames` : le client est trop lent.
  - `bytes` : la mémoire partagée était pleine à ce moment-là.
  - `capacity` : le message est plus volumineux que la totalité de la mémoire. Une valeur valide de `userevents_bytes` empêche ce cas.

### Métriques des pools de files d’attente sortantes {#outbound-queue-pool-metrics}

Le Hub conserve les données destinées aux connexions lentes dans trois pools. Le label `pool` a la valeur `relay`, `worker` ou `userevents`. Consultez la section [Mémoire pour les connexions lentes](#memory-for-slow-connections).

| Métrique | Type | Labels | Signification |
| --- | --- | --- | --- |
| `leapmux_sendq_pool_capacity_bytes` | Jauge | `pool` | La taille du pool. |
| `leapmux_sendq_pool_used_bytes` | Jauge | `pool` | La mémoire utilisée. |
| `leapmux_sendq_pool_members` | Jauge | `pool` | Les connexions qui utilisent le pool. |
| `leapmux_sendq_pool_evictions_total` | Compteur | `pool` | Les connexions que le Hub a fermées pour libérer de la mémoire. |
| `leapmux_sendq_pool_overcommits_total` | Compteur | `pool` | Le nombre de fois où une connexion a obtenu son minimum alors que le pool était plein. Une augmentation régulière signifie que le pool est trop petit. |
| `leapmux_sendq_lane_sheds_total` | Compteur | `pool` | Les canaux que le Hub a fermés pour libérer de la mémoire, alors que leur connexion restait ouverte. Le client ouvre à nouveau le canal. |
| `leapmux_sendq_giveups_total` | Compteur | `pool`, `reason` | Les connexions que le Hub a fermées parce que leur file d’attente a échoué. |

`leapmux_sendq_giveups_total` a deux autres valeurs de label :

- **`reason` :** `stall`, `write_timeout` ou `write_error` pour une connexion lente ou interrompue, `over_budget` pour une connexion qui a trop de données en attente, et `pool_pressure` pour un pool plein.
- **`pool="worker_client"` :** la file d’attente du Worker des modes `solo` et `dev`, lequel s’exécute dans le processus du Hub.

### Métriques des connexions et des admissions refusées {#connection-and-admission-refusal-metrics}

| Métrique | Type | Labels | Signification |
| --- | --- | --- | --- |
| `leapmux_connections_refused_total` | Compteur | `reason` | Les connexions refusées : `too_many_connections` lorsque l’utilisateur a atteint sa limite, ou `credential` pour des identifiants expirés ou révoqués. |
| `leapmux_worker_admissions_refused_total` | Compteur | `stage` | Les Workers au-delà de `max_workers_per_user` : `register` à l’enregistrement, ou `connect` à la connexion. |

## Pages associées {#related}

- [Configuration](/docs/self-hosting/configuration/) : la valeur qui l’emporte, et le choix des adresses, d’une base de données et des limites.
- [Administrer un Hub en cours d’exécution](/docs/self-hosting/admin-cli/) : les commandes qui modifient les paramètres du Hub.
- [Référence de la CLI](/docs/reference/cli-reference/) : les variables de la commande `leapmux` et tous les emplacements de fichiers.
