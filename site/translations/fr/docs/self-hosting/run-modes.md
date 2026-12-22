---
title: "Modes d’exécution"
description: "Comparez les quatre modes de la commande leapmux (hub, worker, solo et dev) : composants exécutés, authentification requise et fonctionnalités de chacun."
type: docs
weight: 2
source_blob: 39f1809fd9f09db756f4a5e34b53972d253604bf
---

La commande `leapmux` comporte quatre modes. Le mode détermine quels composants de LeapMux s’exécutent sur une machine, et qui doit se connecter à un compte. Cette page compare les modes à l’intention de la personne qui gère un serveur.

Si vous voulez seulement savoir comment exécuter LeapMux pour vous-même, lisez plutôt la page [Choisir un type d’installation](/docs/getting-started/choose-a-setup/).

## Les quatre modes {#the-four-modes}

| Mode | Ce qui s’exécute | Usage |
| --- | --- | --- |
| `hub` | Le serveur sur lequel les utilisateurs se connectent à leur compte, sans agents | Une équipe, ou vos propres machines derrière des pare-feu |
| `worker` | Le programme qui exécute les agents et les terminaux, connecté à un Hub | Chaque machine qui contient votre code |
| `solo` | Un Hub et un Worker dans un seul programme, pour une seule personne | Votre propre ordinateur |
| `dev` | Un Hub et un Worker dans un seul programme, avec des comptes | Un test, ou un seul conteneur pour l’ensemble |

Démarrez un mode avec `leapmux daemon <mode> start`, par exemple :

```bash
leapmux daemon hub start
```

`leapmux up` et `leapmux down` sont les formes courtes de `leapmux daemon solo start` et de `leapmux daemon solo stop`. LeapMux s’exécute alors en tant que [service en arrière-plan](/docs/self-hosting/services/). [Dans un conteneur](/docs/self-hosting/containers/), la variable `LEAPMUX_MODE` sélectionne le mode.

{{< callout type="warning" >}}
En mode `hub` ou `dev`, un nouveau Hub appartient à la première personne qui l’ouvre. Par défaut, ces deux modes écoutent en outre sur tous les réseaux de la machine. [Créez l’administrateur](/docs/self-hosting/recover/#create-the-first-administrator) avant de démarrer le Hub.
{{< /callout >}}

## Réseau et authentification {#network-and-sign-in}

| | `hub` | `worker` | `solo` | `dev` |
| --- | --- | --- | --- | --- |
| Écoute sur | `:4327`, tous les réseaux | Rien | `127.0.0.1:4327`, cet ordinateur uniquement | `:4327`, tous les réseaux |
| Authentification dans un navigateur web | Un compte | | Le mot de passe du compte `solo`, que vous définissez à la première visite | Un compte |
| Authentification sur le même ordinateur par le socket local | Un compte | | Aucune | Un compte |
| Ajout d’une adresse sans redémarrage | Non | | Oui, dans **Network Access** | Non |

Seul le compte du système d’exploitation qui exécute LeapMux peut utiliser le socket local de `solo`. LeapMux Desktop en mode Solo utilise ce socket, et n’ouvre par défaut aucun port réseau. Pour atteindre une instance `solo` depuis un autre appareil, consultez la page [Utiliser un téléphone ou un autre ordinateur](/docs/machines/phone-and-other-devices/).

## Fonctionnalités de chaque mode {#features-of-each-mode}

| | `hub` | `solo` | `dev` |
| --- | --- | --- | --- |
| Son propre Worker, sans enregistrement | Non | Oui | Oui |
| [D’autres Workers](/docs/machines/outbound-worker/) peuvent se connecter | Oui | Oui | Oui |
| Plusieurs comptes | Oui | Non | Oui |
| Les nouveaux utilisateurs peuvent s’inscrire eux-mêmes | Désactivé par défaut | Non | Activé par défaut |
| [Clés d’accès](/docs/security/authentication/) et [fournisseurs d’identité](/docs/self-hosting/sign-in-providers/) | Oui | Non | Oui |
| E-mails, récupération de compte et protection contre les robots | Oui | Non | Oui |
| [Accès pour les applications](/docs/self-hosting/app-authorization/) | Oui | Oui | Oui |
| [PostgreSQL, MySQL et d’autres bases de données](/docs/self-hosting/configuration/) | Oui | Oui | Oui |

Pour plusieurs personnes, utilisez `hub`, et exécutez les Workers sur d’autres machines. En mode `dev`, les agents s’exécutent sous le même compte du système d’exploitation que le Hub : ils peuvent donc lire sa base de données et ses clés.

## Fichiers de chaque mode {#files-of-each-mode}

Chaque mode a son propre fichier de configuration et son propre répertoire de données :

```text
~/.config/leapmux/<mode>/<mode>.yaml
~/.local/share/leapmux/<mode>/
```

- Le fichier de configuration est facultatif. La page [Configuration](/docs/self-hosting/configuration/) le décrit.
- Dans les modes `solo` et `dev`, le répertoire de données contient les répertoires `hub/` et `worker/`. Gardez-les ensemble lorsque vous copiez ou déplacez les données.
- Un répertoire de données appartient à un seul mode. Vous ne pouvez pas démarrer `hub` avec les données de `solo`, et aucune commande ne convertit les données.

La page [Référence de la CLI](/docs/reference/cli-reference/) répertorie tous les chemins, y compris pour Windows.

## Pages associées {#related}

- [Héberger un Hub sur votre serveur](/docs/guides/host-a-hub/) : installer `hub` et deux Workers du début à la fin.
- [Exécuter en tant que service](/docs/self-hosting/services/) : le démarrage, l’état, les journaux et les paramètres d’un mode.
- [Référence de configuration](/docs/self-hosting/configuration-reference/) : toutes les options de chaque mode.
- [`leapmux daemon`](/docs/reference/commands/daemon/) : toutes les commandes et options de chaque mode.
