---
title: "Créer une automatisation"
description: "Créez une automatisation : calendrier ou vérification, délai aléatoire, condition Only if, mode Quiet ou Tell Me, et exécution depuis la CLI."
type: docs
weight: 1
source_blob: 16afe5adc70b241e1e25b7e69a05563f6314f48d
---

Créez une automatisation pour démarrer un agent ou exécuter une commande de terminal selon un calendrier, après une vérification ou à partir d’un webhook. Vous pouvez aussi lancer une exécution vous-même.

## Avant de commencer {#before-you-begin}

Vous avez besoin des éléments suivants :

- Une machine (Worker) en ligne. Pour les exécutions avec un agent, installez le programme de l’agent et connectez-vous à votre compte.
- Un dossier de travail, ou **Scratch** pour obtenir un nouveau dossier vide à chaque exécution.

## Créer une automatisation dans l’application {#create-one-in-the-app}

1. Ouvrez le menu **`⋯`** à côté de **Workspaces** dans la barre latérale gauche et choisissez **New Automation…**, ou exécutez **New Automation…** depuis la [palette de commandes](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).
2. Saisissez un nom dans **Name** pour l’automatisation. LeapMux crée un espace de travail portant ce nom lorsque vous enregistrez.
3. Sous **Starts on**, ajoutez un ou plusieurs événements :
   - **Time :** un calendrier tel que `weekdays 09:00` ou `0 */6 * * *`, un fuseau horaire, un délai de démarrage (**Start**) et le comportement à adopter si la machine était éteinte (**Missed**).
   - **Check :** une commande et sa fréquence d’exécution. Consultez la page [Vérifications et conditions](/docs/automations/checks/).
   - **Webhook :** un point de terminaison HTTPS qui démarre une exécution lorsqu’un système externe avertit LeapMux. Consultez la section [Démarrer depuis un webhook](#start-from-a-webhook).
4. Sous **Each run starts**, choisissez **Agent** ou **Terminal**. Sélectionnez la machine, le dossier et le mode Git.
   - Pour **Create New Worktree** et **Create New Branch**, saisissez un préfixe de branche dans **Branch prefix**. Chaque exécution crée une branche unique qui commence par ce préfixe.
   - Une exécution avec un agent démarre avec vos [paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults) pour les nouvelles automatisations (agent, modèle, niveau d’effort et autorisations). Vous pouvez les modifier dans le formulaire.
   - Un rôle peut provenir de votre compte ou de `.leapmux/conf/roles.yaml` dans le dépôt. Chaque exécution lit `.leapmux/conf/roles.yaml` depuis le dossier de travail de l’automatisation, et non depuis le nouveau worktree qu’elle crée.
5. Précisez la tâche.
   - Pour **Agent**, choisissez un rôle, un agent et les autorisations. Rédigez les instructions en Markdown. Une commande slash placée au début de l’instruction ne s’exécute pas en tant que commande.
   - Pour **Terminal**, sélectionnez le shell et saisissez la commande. Le Worker l’exécute directement avec votre compte du système d’exploitation. Le shell reçoit la commande enregistrée, sans la sortie de la vérification ni le texte du webhook.
6. Cliquez sur **Change…** à côté de **Run Options** pour définir une condition, une limite de durée ou les notifications.
7. Cliquez sur **Create Automation**.

{{< screenshot src="automation-form" alt="Le formulaire d’automatisation avec Name et les événements Starts on en haut, et Each run starts avec la machine, le dossier, Scratch, le mode Git, Branch prefix, Base branch et l’instruction en bas" caption="Le formulaire d’automatisation : Name et les événements Starts on en haut, et Each run starts en bas." >}}

Pour modifier une automatisation par la suite, ouvrez le menu **`⋯`** de son espace de travail dans la barre latérale et choisissez **Edit…**. LeapMux ouvre **Configuration** dans l’onglet de l’automatisation. Pour lancer une exécution immédiatement sans attendre un événement, choisissez **Run Now** dans le même menu. Pour une exécution avec un agent, **Run Now with Text…** permet d’ajouter un message.

## Combiner calendriers, vérifications et conditions {#combine-schedules-checks-and-conditions}

Une automatisation peut comporter plusieurs événements sous **Starts on**, ainsi qu’une commande **Only if** sous **Run Options**.

| Votre objectif | Comment l’écrire |
| --- | --- |
| Démarrer dès que l’un des événements se déclenche (**OR**) | Ajoutez plusieurs événements sous **Starts on**. Chaque événement démarre sa propre exécution. |
| Démarrer uniquement lorsque deux vérifications ou conditions sont toutes deux remplies (**AND**) | Combinez-les avec `&&` dans une seule commande de vérification ou dans **Only if**. |

Avec **Create New Worktree** ou **Scratch**, des événements distincts d’une même automatisation peuvent s’exécuter en parallèle, tandis qu’un même événement ne se chevauche jamais. Dans un dossier partagé, une seule exécution travaille à la fois. Consultez la section [Exécutions simultanées](/docs/automations/runs/#overlapping-runs) pour savoir comment se comportent les vérifications, les calendriers et **Run Now** pendant qu’une exécution travaille.

### Étaler les exécutions avec Start (délai aléatoire) {#spread-runs-with-start-random-delay}

Dans un événement planifié, **Start** définit une fenêtre de délai aléatoire après l’heure prévue, par exemple **Up to 15 Minutes Later**. LeapMux choisit un instant aléatoire dans cette fenêtre pour chaque exécution afin que les tâches planifiées à l’heure pile ne sollicitent pas toutes un service externe en même temps.

### Contrôler les exécutions avec Only if {#control-runs-with-only-if}

**Only if** est une commande qui s’exécute avant chaque exécution planifiée ou déclenchée par une vérification. Le code de sortie `0` autorise le démarrage de l’exécution, `1` ignore l’exécution, et `2` ou plus constitue une erreur.

- Une condition s’exécute avant chaque exécution : pour un événement de vérification, elle peut donc s’exécuter à chaque intervalle.
- **Run Now** n’évalue pas la condition. Cette action démarre l’exécution directement.
- La page [Vérifications et conditions](/docs/automations/checks/) montre comment écrire une commande **Only if** sans masquer les erreurs.

## Démarrer depuis un webhook {#start-from-a-webhook}

Un événement webhook démarre une automatisation lorsqu’un script externe, une tâche de CI ou un service envoie une requête HTTPS au Hub. Choisissez l’un des deux modes suivants :

| Mode | Autorisation requise | Corps | Worker hors ligne |
| --- | --- | --- | --- |
| **Doorbell** | `automation:fire` | Vide uniquement | Renvoie `503` |
| **Sealed Mailbox** | `automation:deposit` | Charge utile chiffrée de bout en bout | En file d’attente sur le Hub pendant 24 heures au maximum |

{{< screenshot src="automation-webhook" alt="Le formulaire d’automatisation affichant un événement Webhook avec les modes Doorbell et Sealed Mailbox, l’URL du point de terminaison, les contrôles du secret de signature et la limitation de débit" caption="Configurez un événement webhook Doorbell ou Sealed Mailbox sous Starts on." >}}

- **Doorbell :** envoie une notification vide pour réveiller un Worker en ligne. Utilisez ce mode lorsque l’automatisation lit elle-même l’état le plus récent (par exemple en exécutant `gh` ou `git fetch`).
- **Sealed Mailbox :** chiffre le corps et les en-têtes de la requête avec la clé publique du Worker avant de les envoyer au Hub : le Hub ne stocke donc que du texte chiffré et met les événements en file d’attente pendant que le Worker est hors ligne. Chaque boîte aux lettres de Worker contient au maximum 256 événements en attente ou 16 Mio.
- **Secret de signature :** chaque événement webhook **Sealed Mailbox** peut vérifier une signature HMAC-SHA256 sur le Worker (les événements Doorbell ont un corps vide et n’utilisent pas de secret de signature). Le Worker stocke ce secret en dehors du fichier YAML de l’automatisation. Gérez-le dans le formulaire ou avec `leapmux automation webhook secret set`, `rotate` et `clear`.
- **Limitation de débit et déduplication :** définissez **Max runs per hour** sur l’événement et envoyez un en-tête contenant l’ID de livraison du producteur afin d’éviter les exécutions en double lors des nouvelles tentatives. Consultez les livraisons récentes avec `leapmux automation webhook deliveries <automation>`.
- **Déclencher depuis un script ou un relais :** exécutez `leapmux automation fire` pour un événement Doorbell, `leapmux automation fire --seal` pour chiffrer et déposer une charge utile, ou `leapmux automation relay` à côté d’un producteur de webhooks externe pour sceller le corps brut et l’en-tête de signature avec la clé publique épinglée du Worker et les transférer vers la boîte aux lettres du Hub afin qu’ils soient vérifiés côté Worker. Connectez-vous une fois au Worker pendant qu’il est en ligne afin que la CLI épingle sa clé publique ; vous pourrez ensuite sceller des événements même lorsque le Worker est hors ligne.

## Choisir Quiet ou Tell Me {#choose-quiet-or-tell-me}

Sous **Run Options**, **When a run ends** détermine ce qui se passe lorsqu’une exécution se termine sans problème :

- **Quiet** (par défaut) : une exécution terminée n’apparaît pas dans [Onglets qui ont besoin de vous](/docs/workspace/attention/) et n’émet aucun son de fin de tour. L’agent peut tout de même vous alerter avec `leapmux notify`.
- **Tell Me** : une exécution terminée apparaît dans **Tabs That Need You** et émet le son de fin de tour.

Dans les deux modes, une question, une demande d’approbation, un échec et une exécution qui atteint sa limite de durée vous parviennent tout de même. Consultez la section [Exécutions, nettoyage et modifications par les agents](/docs/automations/runs/#notifications-and-attention).

## Créer et tester depuis la ligne de commande {#create-and-test-from-the-command-line}

Pour une exécution dans un terminal, remplacez `agent` et `instruction` par une section `terminal`. Dans cet exemple, la commande `git status` s’exécute chaque jour du lundi au vendredi. Remplacez `/src/api` par le dossier de votre dépôt.

```yaml
name: Repository status
events:
  - time: weekdays 09:00
terminal:
  working_dir: /src/api
  command: |
    git status --short
```

Enregistrez l’exemple dans le fichier `ci-watch.yaml`. Créez l’automatisation et lancez une exécution.

```sh
leapmux automation create ci-watch.yaml
leapmux automation run "Repository status"
```

Si votre fichier contient des vérifications ou une condition **Only if**, utilisez `leapmux automation test --file ci-watch.yaml` pour les tester sans lancer d’exécution.

Utilisez `leapmux automation apply ci-watch.yaml` pour mettre à jour une automatisation existante à partir du même fichier, ou `leapmux automation export <automation>` pour exporter une automatisation existante au format YAML. Un agent disposant du [skill `leapmux-automations`](/docs/cli/agent-skills/) peut aussi écrire, tester et enregistrer des automatisations pour vous.

Consultez la page [Commandes d’automatisation](/docs/reference/commands/automations/) pour toutes les commandes et toutes les options.

## Pages associées {#related}

- [Vérifications et conditions](/docs/automations/checks/) : codes de sortie, shells, limites de sortie et exemples testés.
- [Exécutions, nettoyage et modifications par les agents](/docs/automations/runs/) : cycle de vie des exécutions, nettoyage des worktrees et restauration des modifications faites par les agents.
- [Mémoire partagée et rôles](/docs/workspace/shared-memory/#tidy-up-regularly) : créez une automatisation qui maintient la mémoire partagée en ordre.
