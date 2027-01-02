---
title: "Configuration"
description: "Définissez les options d’un Hub ou d’un Worker LeapMux : priorité des valeurs, adresses d’écoute, proxys de confiance, base de données et limites."
type: docs
weight: 5
source_blob: 8ca55e31618f440387447d85ec989b11df88478f
---

Ce guide indique où définir une option d’un Hub ou d’un Worker, et quelle valeur l’emporte lorsque vous la définissez à deux endroits. Il vous aide ensuite à choisir les adresses, la base de données et les limites d’un Hub. La page [Référence de configuration](/docs/self-hosting/configuration-reference/) répertorie toutes les options.

Si vous utilisez LeapMux sur un seul ordinateur, vous n’avez rien à configurer.

## Deux emplacements pour les options {#two-places-for-options}

| | Options de démarrage | Paramètres du Hub |
| --- | --- | --- |
| Exemples | Adresses d’écoute, répertoire de données, base de données, toutes les options d’un Worker | Adresse publique, inscription, e-mails, proxys de confiance, limites |
| Emplacement | Fichier de configuration, variables d’environnement et options de ligne de commande | La base de données du Hub |
| Comment les modifier | Modifiez le fichier, puis redémarrez | **Preferences → Administration**, ou `leapmux admin settings` |
| Prise d’effet d’une modification | Après le redémarrage | Immédiatement, à [deux exceptions](/docs/self-hosting/configuration-reference/#hub-settings) près |

## Définir une option de démarrage {#set-a-startup-option}

1. Créez le fichier de configuration du mode, ou ouvrez-le. Le mode est `hub`, `worker`, `solo` ou `dev` :

   ```text
   ~/.config/leapmux/<mode>/<mode>.yaml
   ```

2. Ajoutez l’option, par exemple dans `~/.config/leapmux/hub/hub.yaml` :

   ```yaml
   log_level: debug
   ```

3. Redémarrez LeapMux. Dans les modes `worker`, `solo` et `dev`, un redémarrage met fin aux agents et aux shells en cours d’exécution. Vérifiez donc qu’aucune tâche importante n’est en cours.

   ```bash
   leapmux daemon hub restart
   ```

4. Vérifiez le résultat. La ligne `Readiness` indique `ready`.

   ```bash
   leapmux daemon hub status
   ```

LeapMux n’affiche aucun message pour une clé qu’il ne connaît pas. Si une option n’a aucun effet, vérifiez d’abord son orthographe.

Sous Windows, le fichier est `%APPDATA%\leapmux\<mode>\<mode>.yaml`. La page [Référence de la CLI](/docs/reference/cli-reference/) indique l’emplacement de chaque fichier.

### Utiliser un autre fichier ou un autre répertoire de données {#use-another-file-or-another-data-directory}

Indiquez `--config <path>` pour utiliser un fichier situé à un autre endroit. Le répertoire de données ne se déplace pas avec le fichier. Définissez-le avec `data_dir` dans le fichier, ou avec `--data-dir`.

Le répertoire de données identifie l’instance. Passez la même option `--config` ou `--data-dir` à chaque commande ultérieure, comme `status`, `logs` et `restart`. Exécutez aussi ces commandes avec le même compte du système d’exploitation. Avec `sudo`, le répertoire par défaut est celui de `root` : la commande trouve donc une autre instance, ou n’en trouve aucune.

`leapmux recover` n’utilise un fichier de configuration que si vous l’indiquez avec `--config`. Si votre fichier modifie le répertoire de données, la base de données ou l’emplacement du fichier de clés, indiquez `--config`, même pour le fichier par défaut. La section [Sélectionner le Hub](/docs/self-hosting/recover/#select-the-hub) en explique la raison.

## Quelle valeur l’emporte {#which-value-wins}

Si vous définissez une option à plusieurs endroits, LeapMux utilise la première de ces valeurs :

1. L’option de ligne de commande, comme `--log-level debug`
2. La variable d’environnement, comme `LEAPMUX_HUB_LOG_LEVEL=debug`
3. Le fichier de configuration
4. La valeur par défaut

Deux règles surprennent de nombreux administrateurs :

- **Un service en arrière-plan mémorise ses options de ligne de commande.** Lorsque vous passez une option à `leapmux daemon hub start` ou `restart`, LeapMux l’enregistre. Cette option l’emporte ensuite sur le fichier de configuration à chaque démarrage. Pour un service, privilégiez le fichier de configuration. La page [Exécuter en tant que service](/docs/self-hosting/services/) indique comment modifier les options enregistrées.
- **Un service en arrière-plan ne voit pas les variables de votre shell.** Fournissez-lui un fichier avec `--environment-file`. Consultez la page [Exécuter en tant que service](/docs/self-hosting/services/).

## Exemple : un Hub avec PostgreSQL {#example-a-hub-with-postgresql}

Ce Hub n’accepte que les connexions provenant de sa propre machine, car un [proxy inverse](/docs/self-hosting/reverse-proxy/) avec HTTPS est placé devant lui. Exécutez les commandes avec le compte qui exécute le Hub.

1. Créez le fichier de configuration, et n’autorisez que ce compte à le lire, car il contiendra un mot de passe :

   ```bash
   mkdir -p ~/.config/leapmux/hub
   touch ~/.config/leapmux/hub/hub.yaml
   chmod 600 ~/.config/leapmux/hub/hub.yaml
   ```

2. Ouvrez le fichier dans un éditeur, et ajoutez ces lignes. Remplacez le mot de passe et l’hôte de la base de données. Si le mot de passe contient un caractère spécial, écrivez-le comme dans une URL, par exemple `%40` pour `@`.

   ```yaml
   listen:
     - "127.0.0.1:4327"
   storage:
     type: postgres
     postgres:
       dsn: "postgres://leapmux:<password>@db.internal:5432/leapmux?sslmode=require"
   ```

3. Créez l’administrateur. Sans `--config`, cette commande crée le compte dans une nouvelle base de données SQLite, et non dans PostgreSQL :

   ```bash
   leapmux recover create-admin alice --config ~/.config/leapmux/hub/hub.yaml
   ```

4. Démarrez le Hub. Il lit le fichier par défaut, sans qu’une option soit nécessaire :

   ```bash
   leapmux daemon hub start --startup=boot
   ```

Le Hub conserve tout de même son fichier de clés, `encryption.key`, dans le répertoire de données de cette machine. [Sauvegardez-le](/docs/self-hosting/upgrade-backup-remove/) en même temps que la base de données.

La page [Liste de contrôle pour la production](/docs/self-hosting/production-checklist/) répertorie les autres étapes pour une équipe. Pour Docker, consultez la page [Exécuter dans un conteneur](/docs/self-hosting/containers/).

## Exemple : un Worker sur une petite machine {#example-a-worker-on-a-small-machine}

```yaml
# ~/.config/leapmux/worker/worker.yaml
agent_startup_concurrency: 1
browser_enabled: false
```

Après un redémarrage, ce Worker démarre ses agents l’un après l’autre, afin qu’ils n’occupent pas tous la mémoire en même temps. Il n’ouvre aucun onglet de navigateur. L’adresse du Hub ne figure pas dans ce fichier, car [l’enregistrement](/docs/machines/outbound-worker/) la mémorise.

## Adresses d’écoute {#listen-addresses}

`listen` est la liste des adresses sur lesquelles le Hub écoute. Une entrée est une adresse TCP, ou un socket local pour les programmes de la même machine.

```yaml
listen:
  - "127.0.0.1:4327"
  - "unix:/home/leapmux/hub.sock"
```

| Mode | Adresse par défaut | Qui doit se connecter à un compte |
| --- | --- | --- |
| `hub`, `dev` | `:4327`, c’est-à-dire tous les réseaux de la machine | Tout le monde |
| `solo` | `127.0.0.1:4327`, c’est-à-dire cet ordinateur uniquement | Toute personne qui utilise un navigateur web, une fois que vous avez défini un mot de passe |

- **Votre liste remplace la valeur par défaut.** Avec `listen: ["127.0.0.1:8080"]`, le Hub n’écoute pas sur le port 4327.
- **Le Hub dispose toujours d’un socket local.** Si votre liste n’en contient aucun, LeapMux ajoute son socket par défaut. Une liste qui ne contient qu’un socket désactive TCP.
- **Le socket local de `solo` ne nécessite aucune authentification,** mais seul le compte du système d’exploitation qui exécute LeapMux peut l’utiliser. Dans les modes `hub` et `dev`, un programme doit s’y authentifier aussi.
- **Lorsque vous choisissez un autre socket,** la commande `leapmux` ne le trouve pas d’elle-même. Indiquez `--hub unix:/home/leapmux/hub.sock`. Le répertoire du socket doit exister. Sous Windows, un socket est un canal nommé : `npipe:<name>`.
- **Si LeapMux affiche « the default local socket of the Hub … is … bytes »,** le chemin du socket est trop long pour le système. Définissez la variable `LEAPMUX_RUNTIME_DIR` sur un répertoire au chemin plus court.

Pour connaître les adresses utilisées, exécutez `leapmux admin network status`.

En mode `solo`, vous pouvez ajouter des adresses dans l’application sans redémarrage. Consultez la page [Utiliser un téléphone ou un autre ordinateur](/docs/machines/phone-and-other-devices/).

## Proxys inverses de confiance {#trusted-reverse-proxies}

Derrière un proxy inverse, toutes les connexions proviennent du proxy. Celui-ci indique au Hub l’adresse réelle de l’utilisateur dans un en-tête. N’importe quel client peut envoyer un tel en-tête : le Hub l’ignore donc tant que vous n’avez pas indiqué les proxys auxquels il doit faire confiance.

Si votre proxy définit l’en-tête `Forwarded` au lieu de `X-Forwarded-For`, [sélectionnez cet en-tête](#how-the-hub-reads-the-headers) avant d’ajouter le proxy. Sinon, le Hub lit un en-tête `X-Forwarded-For` que le client a défini, et un client peut choisir sa propre adresse.

Ajoutez l’adresse du proxy dans **Preferences → Administration → Network Access → Trusted reverse proxies**, ou au moyen d’une commande :

```bash
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

Le Hub utilise alors l’adresse réelle pour ses limitations de débit et dans la liste des sessions. Il sait aussi que l’utilisateur s’est connecté en HTTPS, et il définit des cookies sécurisés. Toutes les personnes dont l’authentification ne repose pas encore sur un cookie sécurisé doivent alors se reconnecter à leur compte. Définissez donc d’abord l’adresse publique, en suivant [l’ordre de la page consacrée au proxy](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies).

Une entrée peut prendre les formes suivantes :

| Forme | Exemple |
| --- | --- |
| Une adresse | `192.0.2.10`, `2001:db8::10` |
| Un réseau | `192.168.0.0/24`, `2001:db8::/64` |
| Une plage | `192.168.0.1-192.168.0.100`, ou plus court : `192.168.0.1-100` |
| Un fournisseur | `cloudflare`, `cloudfront` |

La liste comporte au maximum 32 entrées, et deux entrées ne doivent pas se chevaucher.

{{< callout type="warning" >}}
`cloudflare` et `cloudfront` font confiance à tous les clients de ce fournisseur, et pas seulement à votre compte. N’autorisez les connexions à votre serveur que depuis votre propre distribution, ou activez l’authentification des requêtes vers l’origine chez le fournisseur.
{{< /callout >}}

Les plages d’adresses des deux fournisseurs font partie de LeapMux. LeapMux n’en télécharge pas de nouvelles : ajoutez donc vous-même une adresse manquante.

### Comment le Hub lit les en-têtes {#how-the-hub-reads-the-headers}

- Le Hub ne lit que l’en-tête que `trusted_proxy_header` sélectionne. Par défaut, il lit `X-Forwarded-For` et `X-Forwarded-Proto`, que la plupart des proxys définissent.
- Si votre proxy définit plutôt `Forwarded`, sélectionnez cet en-tête dans **Preferences → Administration → Network Access → Header of the trusted proxies**, ou avec `leapmux admin settings set trusted_proxy_header forwarded`. Faites-le avant d’ajouter l’adresse du proxy. Votre proxy doit remplacer cet en-tête. Sinon, un client peut choisir sa propre adresse.
- Le Hub lit la liste des adresses de droite à gauche, et retient la première adresse à laquelle vous ne faites pas confiance.
- Si l’en-tête est mal formé, ou si vous faites confiance à toutes les adresses qu’il contient, le Hub ne connaît pas l’adresse de l’utilisateur. Il n’essaie jamais l’autre en-tête.

## Choisir une base de données {#choose-a-database}

`storage.type` sélectionne la base de données du Hub. LeapMux crée les tables et les met à jour au démarrage du Hub. Aucune commande ne transfère les données d’un type à un autre. Faites donc votre choix avant d’inviter d’autres personnes.

| `storage.type` | Quand le choisir |
| --- | --- |
| `sqlite` (par défaut) | Vous exécutez le Hub sur un seul serveur. Ce type ne nécessite aucun autre programme. |
| `postgres` | Vous souhaitez une base de données externe, par exemple avec des sauvegardes gérées. C’est le meilleur choix pour une équipe. |
| `mysql` | Votre équipe utilise déjà MySQL. |
| `cockroachdb`, `yugabytedb`, `tidb` | Votre équipe utilise déjà cette base de données. TiDB nécessite [une préparation supplémentaire](/docs/self-hosting/configuration-reference/#mysql-and-tidb). |

La page [Référence de configuration](/docs/self-hosting/configuration-reference/#storage-backends) indique la forme de l’adresse de chaque base de données.

{{< callout type="warning" >}}
**N’exécutez qu’un seul Hub par base de données.** Un deuxième Hub refuse de démarrer, y compris avec PostgreSQL. Une base de données externe vous offre de meilleures sauvegardes, mais ne permet pas d’ajouter un deuxième Hub pour absorber plus de charge.
{{< /callout >}}

[Après un plantage](/docs/self-hosting/services/#after-a-crash), attendez 30 secondes avant de redémarrer le Hub. Dans les modes `solo` et `dev`, LeapMux attend de lui-même.

## Limites par utilisateur {#limits-for-each-user}

Le paramètre `limits` protège le Hub contre un utilisateur qui ouvrirait trop d’éléments. La plupart des équipes n’atteignent jamais les valeurs par défaut.

- **`max_connections_per_user`** a la valeur `32`. Une fenêtre ouverte de l’application web utilise deux connexions, quel que soit le nombre de Workers. La valeur par défaut suffit donc pour 16 fenêtres. Les commandes `leapmux` en cours d’exécution et les tunnels comptent aussi. Une fenêtre qui affiche un onglet de navigateur ou un onglet Computer ouvre une connexion de plus pour la vidéo. Le Hub compte ces connexions séparément, avec la même limite. Lorsqu’un utilisateur atteint une limite, le Hub refuse la connexion suivante de ce type et conserve celles qui sont ouvertes.
- **`max_workers_per_user`** a la valeur `64`. Une machine à laquelle LeapMux se connecte via SSH compte aussi. Un utilisateur qui a atteint la limite ne peut pas ajouter d’autre machine.

Cette commande autorise 64 connexions. La valeur `0` désactive une limite.

```bash
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

Le Hub limite aussi la mémoire que les connexions lentes peuvent utiliser. Il en détermine lui-même la quantité, et la section [Mémoire pour les connexions lentes](/docs/self-hosting/configuration-reference/#memory-for-slow-connections) explique dans quels cas la modifier.

## Pages associées {#related}

- [Référence de configuration](/docs/self-hosting/configuration-reference/) : l’ensemble des clés, options et paramètres.
- [Proxy inverse](/docs/self-hosting/reverse-proxy/) : HTTPS devant le Hub, avec des fichiers testés.
- [Exécuter en tant que service](/docs/self-hosting/services/) : démarrer, arrêter et modifier un service en arrière-plan.
- [Modèle de confiance](/docs/security/trust-model/) : ce que le Hub peut voir.
