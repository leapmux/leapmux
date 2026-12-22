---
title: "Liste de contrôle pour la production"
description: "Vérifiez un Hub LeapMux avant que votre équipe l’utilise : compte, base de données, administrateur, HTTPS, accès, Workers, sauvegardes et supervision."
type: docs
weight: 1
source_blob: 93647db98c2e1f96b97980a87c56030788743774
---

Parcourez cette liste avant que d’autres personnes utilisent votre Hub. Chaque élément énonce une condition à remplir et renvoie à la page qui l’explique.

Si vous n’avez pas encore de Hub, commencez par la page [Héberger un Hub sur votre serveur](/docs/guides/host-a-hub/). Ce guide couvre les éléments qui portent la mention « dans le guide ». L’ordre des trois premières sections est important, car un nouveau Hub sans administrateur appartient à la première personne qui l’ouvre.

```mermaid
flowchart LR
    People["Navigateurs, LeapMux Desktop<br/>et la commande leapmux"]
    Workers["Workers"]
    subgraph Server["Le serveur du Hub"]
        Proxy["Proxy inverse<br/>ports 80 et 443"]
        Hub["Hub<br/>127.0.0.1:4327"]
        Data[("Base de données et<br/>encryption.key")]
        Proxy --> Hub
        Hub --> Data
    end
    People -->|"HTTPS"| Proxy
    Workers -->|"HTTPS"| Proxy
```

Tout le monde se connecte au proxy, y compris les Workers. Un Worker n’a besoin d’aucun port ouvert, et personne n’atteint le Hub sans passer par le proxy.

## Préparer le serveur {#prepare-the-server}

- [ ] **Compte :** le Hub s’exécute sous son propre compte, jamais en tant que `root`. Ce compte n’a besoin de `sudo` que pour installer, démarrer ou redémarrer le service, et vous lui avez retiré ce droit immédiatement après. (Dans le guide)
- [ ] **Base de données :** SQLite suffit pour un seul serveur. Choisissez PostgreSQL si vous souhaitez des sauvegardes gérées. LeapMux ne dispose d’aucune commande pour transférer les données par la suite. Consultez la section [Choisir une base de données](/docs/self-hosting/configuration/#choose-a-database).
- [ ] **Adresse :** dans le fichier de configuration, `listen` a la valeur `127.0.0.1:4327`, afin que seul le proxy atteigne le Hub. (Dans le guide)
- [ ] **Secrets sur le disque :** si le fichier de configuration contient un mot de passe de base de données, les droits d’accès du fichier sont `0600`. LeapMux protège lui-même `encryption.key`.

## Avant que le Hub soit accessible {#before-the-hub-is-reachable}

- [ ] **Administrateur :** le premier administrateur existe. Créez-le avec [`leapmux recover create-admin`](/docs/self-hosting/recover/). Si le fichier de configuration sélectionne une autre base de données ou un autre répertoire de données, ajoutez `--config <file>`. (Dans le guide)
- [ ] **Démarrage :** le service utilise `--startup=boot`. Redémarrez une fois le serveur, puis vérifiez avec `leapmux daemon hub status` que le Hub fonctionne de nouveau. Consultez la page [Exécuter en tant que service](/docs/self-hosting/services/). (Dans le guide)

## HTTPS {#https}

- [ ] **Proxy :** le Hub a son propre nom d’hôte avec HTTPS, et le proxy bloque `/metrics`. Consultez la page [Proxy inverse](/docs/self-hosting/reverse-proxy/). (Dans le guide)
- [ ] **Paramètres du Hub :** vous avez défini **Public base URL**, **Secure cookies** et **Trusted reverse proxies**, [dans cet ordre](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies). Sans le dernier, le Hub voit l’adresse du proxy pour tous les utilisateurs : les mots de passe erronés d’une seule personne peuvent donc bloquer l’accès de tous. (Dans le guide)

## Utilisateurs {#people}

- [ ] **Comptes :** vous avez décidé comment les utilisateurs obtiennent un compte. L’inscription est désactivée par défaut. [Créez les comptes vous-même](/docs/self-hosting/admin-cli/), utilisez [un fournisseur d’identité](/docs/self-hosting/sign-in-providers/), ou activez **Open sign-up** dans **Preferences → Administration → Sign-Up & Access**.
- [ ] **Deuxième administrateur :** `leapmux admin user grant-admin <user>` donne un accès d’administrateur à une deuxième personne, au cas où la première ne serait pas disponible.
- [ ] **E-mails :** le Hub est configuré pour envoyer des e-mails, si les utilisateurs doivent pouvoir remplacer eux-mêmes un mot de passe perdu. Définissez **SMTP relay** dans **Preferences → Administration → Email (SMTP)**.
- [ ] **Sécurité :** vous avez lu la [liste de contrôle pour les administrateurs](/docs/security/authentication/) et [ce que le Hub peut voir](/docs/security/trust-model/).
- [ ] **Workers :** chaque personne [enregistre ses propres Workers](/docs/machines/outbound-worker/), car un Worker ne sert qu’un seul compte. Sur un serveur, chaque Worker utilise `--startup=boot`.
- [ ] **Droits des agents :** aucun Worker ne s’exécute en tant que `root`. Le compte de chaque Worker ne peut pas utiliser `sudo` sans mot de passe, car sinon tout agent de cette machine [peut devenir `root`](/docs/security/trust-model/#what-an-agent-can-reach). (Dans le guide)

## Exploitation {#operation}

- [ ] **Sauvegarde :** une tâche copie ensemble la base de données et `encryption.key`, et stocke la copie sous forme chiffrée sur une autre machine. Vous avez restauré une copie à titre de test. Les conversations des agents ne se trouvent pas sur le Hub : sauvegardez donc aussi les Workers. Consultez la page [Mise à niveau, sauvegarde et désinstallation](/docs/self-hosting/upgrade-backup-remove/).
- [ ] **Disponibilité :** un outil de supervision interroge [`https://hub.example.com/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints) et vous alerte lorsque la réponse n’est pas `200`. Cette surveillance est nécessaire, car [LeapMux ne redémarre pas un service après un plantage](/docs/self-hosting/services/#after-a-crash).
- [ ] **Métriques :** Prometheus lit `http://127.0.0.1:4327/metrics` sur le serveur. Surveillez d’abord les métriques suivantes :
  - `leapmux_active_workers` : le nombre de Workers connectés
  - `leapmux_connections_refused_total` : les connexions que le Hub a refusées, par exemple parce qu’un utilisateur a atteint la limite
  - `leapmux_sendq_pool_overcommits_total` : une hausse constante signifie que [la mémoire pour les connexions lentes](/docs/self-hosting/configuration-reference/#memory-for-slow-connections) est insuffisante
- [ ] **Journaux :** le Hub conserve les journaux du démarrage actuel et des dix démarrages précédents, et [12 Mio au maximum pour chaque démarrage](/docs/self-hosting/services/#check-status-and-logs). Collectez-les sur un autre système si vous avez besoin de plus.

## Tester le résultat {#test-the-result}

Exécutez ces commandes sur votre propre ordinateur, avec le nom de votre Hub :

```bash
curl -s https://hub.example.com/readyz
curl -s -o /dev/null -w '%{http_code}\n' https://hub.example.com/metrics
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:<worker>
```

La première commande affiche `ok`. La deuxième affiche `404` ou `403`. La dernière affiche le temps nécessaire à un message pour aller jusqu’au Worker et revenir.

## Pages associées {#related}

- [Résoudre les problèmes de services et de conteneurs](/docs/troubleshooting/services-and-containers/) : le Hub ne démarre pas ou est inaccessible.
- [Exécuter dans un conteneur](/docs/self-hosting/containers/) : le même Hub avec Docker ou Compose.
- [Référence de configuration](/docs/self-hosting/configuration-reference/) : toutes les clés, tous les points de terminaison de contrôle d’état et toutes les métriques.
