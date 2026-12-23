---
title: "Auto-hébergement"
description: "Gérez un Hub LeapMux pour une équipe ou pour vos propres machines : installation, accès en HTTPS, comptes, Workers, sauvegardes et mises à niveau."
type: docs
weight: 8
sidebar:
  open: false
source_blob: 3fcbb30ac09e3cadf91c7a047167f437c51d579a
---

Cette section s’adresse à la personne qui gère un Hub, c’est-à-dire le serveur auquel se connectent une équipe ou vos propres machines. Si vous utilisez LeapMux sur un seul ordinateur, avec LeapMux Desktop ou `leapmux up`, vous n’en avez pas besoin.

Commencez par la page [Héberger un Hub sur votre serveur](/docs/guides/host-a-hub/). Elle part d’un serveur vide et aboutit à un Hub accessible en HTTPS, avec deux Workers. Consultez ensuite la page [Liste de contrôle pour la production](/docs/self-hosting/production-checklist/) avant que d’autres personnes ne se connectent à leur compte.

## Installer et exécuter le Hub {#set-up-and-run-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/production-checklist/" title="Liste de contrôle pour la production" icon="check-circle" subtitle="Les conditions à remplir avant que votre équipe utilise le Hub." >}}
  {{< card link="/docs/self-hosting/run-modes/" title="Modes d’exécution" icon="server" subtitle="Ce qu’exécutent hub, worker, solo et dev, et qui doit se connecter à un compte." >}}
  {{< card link="/docs/self-hosting/services/" title="Exécuter en tant que service" icon="play" subtitle="Démarrage à l’ouverture de session ou avec le système, état, journaux et paramètres enregistrés." >}}
  {{< card link="/docs/self-hosting/containers/" title="Exécuter dans un conteneur" icon="cube" subtitle="Docker et Compose, votre propre image avec un agent, et l’utilisateur du conteneur." >}}
  {{< card link="/docs/self-hosting/upgrade-backup-remove/" title="Mise à niveau, sauvegarde et désinstallation" icon="refresh" subtitle="Sauvegarder les données, installer une nouvelle version et revenir en arrière." >}}
{{< /cards >}}

## Configurer le Hub {#configure-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/configuration/" title="Configuration" icon="cog" subtitle="Où définir une option, quelle valeur l’emporte et quelle base de données choisir." >}}
  {{< card link="/docs/self-hosting/configuration-reference/" title="Référence de configuration" icon="document-text" subtitle="L’ensemble des options, paramètres, métriques et points de terminaison de contrôle d’état." >}}
  {{< card link="/docs/self-hosting/reverse-proxy/" title="Proxy inverse" icon="globe-alt" subtitle="HTTPS avec Caddy, nginx, Traefik, HAProxy ou Apache." >}}
{{< /cards >}}

## Gérer les utilisateurs et les machines {#manage-people-and-machines}

{{< cards >}}
  {{< card link="/docs/self-hosting/managing-workers/" title="Gérer les Workers" icon="chip" subtitle="Enregistrer des machines à l’aide d’un script, les déplacer ou les supprimer." >}}
  {{< card link="/docs/self-hosting/worker-browser/" title="Navigateur sur un Worker" icon="desktop-computer" subtitle="Préparer une machine pour les onglets de navigateur." >}}
  {{< card link="/docs/self-hosting/sign-in-providers/" title="Fournisseurs d’identité" icon="key" subtitle="Se connecter avec GitHub, Google, Apple ou le compte de votre entreprise." >}}
  {{< card link="/docs/self-hosting/app-authorization/" title="Autorisation des applications" icon="shield-check" subtitle="Décider quelles applications peuvent demander à vos utilisateurs un accès à leur compte." >}}
  {{< card link="/docs/self-hosting/admin-cli/" title="Administrer un Hub en cours d’exécution" icon="terminal" subtitle="Créer des comptes, mettre fin à des sessions et émettre des jetons." >}}
  {{< card link="/docs/self-hosting/recover/" title="Récupérer l’accès" icon="support" subtitle="Créer le premier administrateur, ou agir lorsque personne ne peut se connecter." >}}
{{< /cards >}}

Avant d’ouvrir le Hub à d’autres personnes, lisez aussi la page [Modèle de confiance](/docs/security/trust-model/). Elle indique ce que le Hub peut voir.

## Où effectuer chaque modification {#where-to-change-what}

L’administration de LeapMux s’effectue à trois endroits. L’application et `leapmux admin` nécessitent un Hub en cours d’exécution et un administrateur qui peut se connecter à son compte. `leapmux recover` ne nécessite ni l’un ni l’autre. Cette commande agit directement sur les fichiers du Hub, sur le serveur.

| Tâche | Dans l’application | `leapmux admin` | `leapmux recover` |
| --- | --- | --- | --- |
| Modifier les paramètres du Hub, comme l’inscription, les e-mails et les limites | **Preferences → Administration** | `settings`, `captcha`, `rate-limit` | Non |
| Consulter les adresses d’écoute | Uniquement en mode `solo` : **Network Access** | `network status` | Non |
| Configurer les fournisseurs d’identité | Non | `idp` | Non |
| Gérer les applications destinées à tous les utilisateurs | **Hub-Wide Apps** | `app` | Non |
| Créer, modifier et supprimer des comptes | Non | `user` | `create-admin` pour le premier administrateur, et `reset-password` |
| Mettre fin aux sessions d’autres personnes et invalider leurs jetons | Non | `session`, `api-token`, `delegation-token` | Non |
| Gérer les Workers et les clés d’enregistrement | Les vôtres, dans la section **Workers** | `worker`, pour tous les utilisateurs | Non |
| Modifier les clés de chiffrement | Non | Non | `encryption-key` |
| Vérifier ou mettre à jour le schéma de la base de données | Non | Non | `db` |

Dans les modes `hub` et `dev`, les adresses d’écoute se modifient dans le [fichier de configuration](/docs/self-hosting/configuration/).
