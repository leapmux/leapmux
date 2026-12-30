---
title: "Créer une automatisation"
description: "Créez une automatisation : calendrier ou vérification, délai aléatoire, condition Only if, mode Quiet ou Tell Me, et exécution depuis la CLI."
type: docs
weight: 1
source_blob: 92031f02a7168732f433a5f9cba8e5bc69edb9fb
---

Une automatisation démarre un agent de programmation sur l’une de vos machines selon un calendrier, lorsqu’une commande de vérification échoue ou lorsque vous la lancez vous-même. Cette page montre comment en créer une et comment fonctionnent ses options.

## Avant de commencer {#before-you-begin}

Vous avez besoin des éléments suivants :

- Une machine (Worker) en ligne sur laquelle le programme de l’agent est installé et connecté à son compte.
- Un dossier pour l’agent, ou **Scratch** pour obtenir un nouveau dossier vide à chaque exécution.

## Créer une automatisation dans l’application {#create-one-in-the-app}

1. Ouvrez le menu **`⋯`** à côté de **Workspaces** dans la barre latérale gauche et choisissez **New Automation…**, ou exécutez **New Automation…** depuis la [palette de commandes](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).
2. Saisissez un nom dans **Name** pour l’automatisation. LeapMux crée un espace de travail portant ce nom lorsque vous enregistrez.
3. Sous **Starts on**, ajoutez un ou plusieurs événements :
   - **Time :** un calendrier tel que `weekdays 09:00` ou `0 */6 * * *`, un fuseau horaire, un délai de démarrage (**Start**) et le comportement à adopter si la machine était éteinte (**Missed**).
   - **Check :** une commande et sa fréquence d’exécution. Consultez la page [Vérifications et conditions](/docs/automations/checks/).
4. Sous **Each run starts**, choisissez la machine, le dossier, le mode Git, le rôle, l’agent et les autorisations.
   - Pour **Create New Worktree** et **Create New Branch**, saisissez un préfixe de branche dans **Branch prefix**. Chaque exécution crée une branche unique qui commence par ce préfixe.
   - Une nouvelle automatisation démarre avec vos [paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults) pour les nouvelles automatisations (agent, modèle, niveau d’effort et autorisations). Vous pouvez les modifier dans le formulaire.
   - Un rôle peut provenir de votre compte ou de `.leapmux/conf/roles.yaml` dans le dépôt. Chaque exécution lit `.leapmux/conf/roles.yaml` depuis le dossier de travail de l’automatisation, et non depuis le nouveau worktree qu’elle crée.
5. Décrivez la tâche dans le champ d’instructions. Une commande slash placée au début de l’instruction ne s’exécute pas en tant que commande.
6. Cliquez sur **Change…** à côté de **Run Options** pour définir une condition, une limite de durée ou les notifications.
7. Cliquez sur **Create Automation**.

{{< screenshot src="automation-form" alt="La boîte de dialogue d’automatisation affichant Name et les événements Starts on en haut, et Each run starts avec la machine, le dossier, Scratch, le mode Git, Branch prefix, Base branch et l’instruction en bas" caption="Le formulaire d’automatisation : Name et les événements Starts on en haut, et Each run starts en bas." >}}

Pour modifier une automatisation par la suite, ouvrez le menu **`⋯`** de son espace de travail dans la barre latérale et choisissez **Edit…**. Pour lancer une exécution immédiatement sans attendre un événement, choisissez **Run Now** ou **Run Now with Text…** dans le même menu.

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

## Choisir Quiet ou Tell Me {#choose-quiet-or-tell-me}

Sous **Run Options**, **When a run ends** détermine ce qui se passe lorsqu’une exécution se termine sans problème :

- **Quiet** (par défaut) : une exécution terminée n’apparaît pas dans [Onglets qui ont besoin de vous](/docs/workspace/attention/) et n’émet aucun son de fin de tour. L’agent peut tout de même vous alerter avec `leapmux notify`.
- **Tell Me** : une exécution terminée apparaît dans **Tabs That Need You** et émet le son de fin de tour.

Dans les deux modes, une question, une demande d’approbation, un échec et une exécution qui atteint sa limite de durée vous parviennent tout de même. Consultez la section [Exécutions, nettoyage et modifications par les agents](/docs/automations/runs/#notifications-and-attention).

## Créer et tester depuis la ligne de commande {#create-and-test-from-the-command-line}

Écrivez une automatisation dans un fichier YAML, testez ses commandes de vérification sans créer d’exécution, puis enregistrez-la sur le Worker :

```sh
leapmux automation test --file ci-watch.yaml
leapmux automation create ci-watch.yaml
leapmux automation run "Watch CI on main"
```

Utilisez `leapmux automation apply ci-watch.yaml` pour mettre à jour une automatisation existante à partir du même fichier, ou `leapmux automation export <automation>` pour exporter une automatisation existante au format YAML. Un agent disposant du [skill `leapmux-automations`](/docs/cli/agent-skills/) peut aussi écrire, tester et enregistrer des automatisations pour vous.

Consultez la page [Commandes d’automatisation](/docs/reference/commands/automations/) pour toutes les commandes et toutes les options.

## Pages associées {#related}

- [Vérifications et conditions](/docs/automations/checks/) : codes de sortie, shells, limites de sortie et exemples testés.
- [Exécutions, nettoyage et modifications par les agents](/docs/automations/runs/) : cycle de vie des exécutions, nettoyage des worktrees et restauration des modifications faites par les agents.
- [Mémoire partagée et rôles](/docs/workspace/shared-memory/#tidy-up-regularly) : créez une automatisation qui maintient la mémoire partagée en ordre.
