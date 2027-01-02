---
title: "Exécutions, nettoyage et modifications par les agents"
description: "Exécutions d’automatisation : limites de durée, notifications, nettoyage des worktrees et branches, confiance et restauration des modifications d’un agent."
type: docs
weight: 3
source_blob: 2ab0b408ba3e47849bbba4b137c7b7e36d8f7c0a
---

Chaque fois qu’une automatisation démarre, LeapMux ouvre une exécution dans l’espace de travail de cette automatisation. Cette page explique ce qui appartient à une exécution, comment le nettoyage traite ses fichiers et ses branches, comment fonctionnent les notifications et comment examiner ou annuler les modifications qu’un agent a apportées à une automatisation.

## Consulter les exécutions {#inspect-runs}

Dans la barre latérale gauche, chaque automatisation dispose de sa propre ligne d’espace de travail. Ouvrez le menu **`⋯`** de l’espace de travail et choisissez **Show Runs…** (ou cliquez sur **Show Runs** sur une carte d’automatisation dans [Onglets qui ont besoin de vous](/docs/workspace/attention/)) pour ouvrir la vue **Runs** de l’onglet de l’automatisation.

{{< screenshot src="automations-in-the-sidebar" alt="La barre latérale gauche avec la ligne d’espace de travail d’une automatisation, ses onglets d’exécution et une carte d’alerte d’automatisation sous Workspaces" caption="Chaque automatisation dispose de son propre espace de travail dans la barre latérale et de ses alertes sous Workspaces." >}}

Si l’espace de travail ne contient aucun onglet, cliquez sur son nom pour ouvrir l’onglet de l’automatisation. Avant même la première exécution, **Runs** affiche le calendrier ainsi que la date et l’heure de la prochaine exécution ou vérification. Cliquez sur **Run Now** pour lancer une exécution.

Ouvrez **Configuration** pour modifier l’automatisation et **Versions** pour comparer les modifications. Ouvrez une exécution pour consulter la discussion ou la sortie du terminal dans un onglet distinct. Si vous fermez l’onglet de l’automatisation, le calendrier reste en vigueur et les exécutions en cours se poursuivent.

{{< screenshot src="automation-workspace" alt="Calendrier et prochaine exécution de Review Dependabot PRs dans l’onglet de l’automatisation" caption="Sélectionner l’espace de travail ne lance aucune exécution." >}}

{{< screenshot src="automation-runs" alt="La vue Runs répertoriant les exécutions récentes avec leur état, la durée écoulée et les boutons pour ouvrir, arrêter, mettre en pause ou exécuter maintenant" caption="Consultez les exécutions récentes, mettez l’automatisation en pause ou reprenez-la, ou démarrez une exécution immédiatement." >}}

Dans la barre latérale, l’onglet principal de chaque exécution affiche un badge en forme d’horloge. Dans la vue **Runs**, ce badge apparaît sur la ligne de l’exécution. Il indique le temps écoulé depuis le début de l’exécution. Survolez le badge pour connaître l’heure exacte de début.

Chaque ligne indique l’état de l’exécution, ce qui l’a démarrée (un calendrier, une vérification, un événement webhook ou un démarrage manuel), sa durée d’exécution et tout dossier ou branche que le nettoyage a conservé. Vous pouvez aussi lister et consulter les exécutions avec `leapmux automation runs <automation>`, et consulter les événements webhook acceptés, rejetés, dédupliqués ou bloqués par la limitation de débit avec `leapmux automation webhook deliveries <automation>`.

## Ce qui appartient à une exécution et quand elle se termine {#what-belongs-to-a-run-and-when-it-ends}

Une exécution dans un terminal ouvre un onglet de terminal. Le code de sortie 0 indique un succès. Tout autre code de sortie indique un échec. **Open** affiche la sortie du terminal sans relancer la commande. Pour la relancer, choisissez **Run Now**.

Une exécution avec un agent possède son onglet d’agent principal ainsi que tout onglet d’agent ou de terminal qu’elle ouvre sur le même Worker, directement ou par l’intermédiaire d’un autre onglet enfant. Un agent qu’une exécution ouvre sur une autre machine s’exécute de manière indépendante et n’appartient pas à l’exécution.

- **Limite de durée :** **A run stops after** limite le temps pendant lequel une exécution travaille. Le minuteur se met en pause pendant que l’exécution attend votre réponse à une demande d’approbation ou à une question. Si vous mettez manuellement la file d’attente de l’agent en pause, le minuteur continue de s’écouler.
- **Une fois l’exécution terminée :** après une exécution avec un agent, le programme de l’agent reste ouvert pendant 10 minutes ou jusqu’à la limite de durée de l’exécution si celle-ci est atteinte plus tôt. LeapMux arrête ensuite le programme. Vous pouvez toujours lire la conversation, et un message de votre part redémarre le programme pour la poursuivre.
- **Alarmes à l’intérieur d’une exécution :** si un agent planifie une suite avec sa propre alarme intégrée ou une pause en arrière-plan, cette alarme s’exécute dans le processus de l’agent et disparaît lorsque LeapMux arrête le programme. Utilisez plutôt `leapmux agent send <agent> "<message>" --at <time>` : LeapMux enregistre les messages planifiés dans la file d’attente et compte un message planifié en attente comme un travail actif de l’exécution.
- **Reprendre la main sur une exécution :** lorsque vous envoyez un message à l’agent d’une exécution, LeapMux met fin à la limite de durée de l’exécution, garde le programme d’agent ouvert une fois l’exécution terminée et exclut cette exécution du nettoyage automatique. Une fois l’exécution terminée, **Failover to Another Agent…**, dans le menu de son onglet, a le même effet, et l’exécution se poursuit avec le nouvel agent. Tant que cette exécution travaille, elle suit les [règles relatives aux exécutions simultanées](#overlapping-runs) ci-dessous.
- **Rouvrir un onglet fermé :** lorsque vous fermez l’onglet principal d’une exécution avec un agent, l’exécution se termine. Si vous [rouvrez l’onglet](/docs/workspace/tabs/#reopen-a-closed-tab), il appartient de nouveau à la même exécution, et son programme d’agent ne démarre que lorsque vous envoyez un message. Une fois l’exécution terminée, il en va de même pour chaque onglet d’agent qu’elle a ouvert, tant que l’onglet de l’exécution elle-même est ouvert.
- **Messages d’un autre agent :** un message qu’un autre agent envoie à une exécution terminée attend dans la file d’attente jusqu’à ce que vous la repreniez, car vous seul pouvez poursuivre une exécution terminée.
- **Épingler un onglet :** choisir **Pin Tab** sur un onglet d’exécution protège cette exécution contre le nettoyage automatique.

## Exécutions simultanées {#overlapping-runs}

Ce qui se passe pendant qu’une exécution travaille déjà dépend de ce qui tente de démarrer ensuite et du fait que les exécutions partagent ou non un dossier :

| Ce qui tente de démarrer | Même événement ou exécution manuelle | Autre événement ou exécution manuelle, dossier partagé | Autre événement ou exécution manuelle, **Create New Worktree** ou **Scratch** |
| --- | --- | --- | --- |
| Vérification | Attend la fin de l’exécution, puis attend 30 minutes | Attend, puis s’exécute immédiatement après la fin de l’exécution | Continue de s’exécuter à son propre intervalle |
| Planification horaire | Enregistre **Skipped** et passe à l’heure planifiée suivante | Enregistre **Skipped** et passe à l’heure planifiée suivante | Démarre sa propre exécution en parallèle |
| **Run Now** | Refuse de démarrer une seconde exécution manuelle | Refuse de démarrer | Démarre une exécution manuelle en parallèle |
| **Run Now with Text…** (avec un agent uniquement) | Met votre texte en file d’attente pour l’exécution manuelle active | Refuse de démarrer | Démarre une exécution manuelle en parallèle |

- **Dossiers partagés :** les exécutions partagent un dossier dans tous les modes sauf **Create New Worktree** et **Scratch** — cela inclut **Use Current State**, **Create New Branch**, **Switch to Branch**, **Use Existing Worktree** et tout dossier hors Git. Une seule exécution travaille à la fois dans un dossier partagé.
- **Exécutions terminées dont le programme d’agent reste ouvert :** une fois terminée, une exécution ne bloque plus les nouvelles exécutions, même si son programme d’agent est encore ouvert. Avant le démarrage de l’exécution suivante pour le même événement ou la même exécution manuelle, ou pour toute exécution dans un dossier partagé, LeapMux arrête d’abord ce programme ouvert.

## Notifications et éléments nécessitant votre attention {#notifications-and-attention}

Dans [Onglets qui ont besoin de vous](/docs/workspace/attention/) :

- Une question, une demande d’approbation, une exécution en échec et une exécution qui atteint sa limite de durée vous parviennent, que l’automatisation soit réglée sur **Quiet** ou sur **Tell Me**.
- Une exécution qui attend votre réponse apparaît dans **Tabs That Need You** même lorsque son onglet est en sourdine.
- Une exécution en échec apparaît sur l’entrée propre à l’automatisation, et non sur l’onglet de l’exécution. Cette entrée disparaît uniquement lorsque vous ouvrez l’exécution depuis cette entrée, lorsque vous fermez l’entrée, lorsque vous envoyez un message pour poursuivre l’exécution, lorsque vous fermez l’onglet de l’exécution ou lorsque vous supprimez l’automatisation.
- Trois exécutions en échec de suite mettent l’automatisation en pause, et trois exécutions non résolues de suite mettent un événement de vérification en pause.
- Trois erreurs de vérification de suite affichent une alerte dans **Tabs That Need You** pendant que la vérification conserve son intervalle. Une erreur **Only if** affiche une alerte immédiatement sans mettre l’automatisation en pause.

## Nettoyage des anciennes exécutions {#cleanup-of-old-runs}

Chaque Worker dispose d’un paramètre de conservation qui détermine combien d’exécutions terminées sont gardées par automatisation. Ouvrez le menu **`⋯`** d’une machine sous **Workers** et choisissez **Automation Runs…** pour sélectionner **Keep a number** ou **Keep all**.

Lorsque le nettoyage supprime une ancienne exécution, il ferme ses onglets et supprime les dossiers qu’elle a créés, selon les règles suivantes :

- **Les modifications non validées et les commits uniques sont conservés :** le nettoyage conserve un worktree lorsqu’il contient des fichiers suivis modifiés ou nouveaux, des fichiers non suivis ou des commits qu’aucune autre branche locale, étiquette ou branche de suivi à distance ne contient. La vue **Runs** indique pourquoi le dossier a été conservé.
- **Les fichiers ignorés par Git disparaissent avec le worktree :** le nettoyage supprime sans demander votre accord les fichiers ignorés en même temps qu’un worktree propre, y compris les plans et les registres dans `.leapmux`. Un clone Git placé dans un dossier ignoré disparaît aussi, avec ses commits.
- **Branches :** pour **Create New Worktree**, le nettoyage supprime la branche de l’exécution lorsqu’aucun commit unique ne risque d’être perdu. Pour **Create New Branch**, le nettoyage applique la même règle et supprime la branche de l’exécution lorsque le checkout n’est plus sur cette branche et qu’aucun commit unique ne risque d’être perdu.
- **Dossiers Scratch :** le nettoyage supprime le dossier Scratch créé par l’exécution, sauf si vous avez repris la main sur l’exécution, épinglé son onglet ou choisi **Keep** lors de la fermeture du dernier onglet.
- **Dossiers qui n’appartiennent pas à l’exécution :** le nettoyage ne supprime jamais le checkout principal, ni un dossier qu’un agent a seulement sélectionné, ni un worktree qu’un agent a créé directement avec `git worktree add` ou `leapmux worktree create`.

## Confiance de dossier pour une exécution {#folder-trust-for-a-run}

Certains agents (GitHub Copilot, Hermes, Grok Build et ZCode) demandent s’il faut faire confiance à chaque nouveau dossier avant de charger les serveurs MCP, les skills ou les hooks du projet. Comme chaque exécution crée un nouveau worktree ou un nouveau dossier Scratch, LeapMux n’arrête jamais une exécution pour poser cette question :

- Si le dossier de l’exécution est un worktree d’un dépôt dont vous avez déjà approuvé le dossier racine dans ce programme d’agent, LeapMux accorde automatiquement la confiance au nouveau worktree dans ce programme.
- Sinon — y compris pour les dossiers **Scratch**, ou lorsque seul un sous-dossier était approuvé — LeapMux n’accorde pas la confiance au nouveau dossier. L’exécution se poursuit sans les éléments du projet qui exigent cette confiance, et la liste des exécutions affiche une remarque indiquant le dossier auquel accorder votre confiance une fois dans un onglet normal.
- Accorder la confiance au worktree d’une exécution ajoute une entrée dans la liste de confiance propre à ce programme d’agent. Le nettoyage supprime cette entrée lorsque le programme permet de la retirer ; sinon, l’entrée reste ensuite dans la liste de configuration de ce programme.

## Lorsqu’un agent modifie une automatisation {#when-an-agent-changes-an-automation}

Un agent dans un onglet peut créer, modifier, mettre en pause ou supprimer immédiatement n’importe quelle automatisation sur vos Workers, y compris celles que vous avez créées.

- Chaque modification effectuée par un agent apparaît dans **Tabs That Need You** en tant que **New Automation**, **Changed Automation** ou **Deleted Automation**.
- Cliquez sur **Review…** (ou sur **Restore…** lorsqu’une automatisation supprimée comportait plusieurs versions) pour voir chaque champ modifié, y compris **Changes since version 1** et **Load Earlier Versions** lorsqu’un agent a modifié une automatisation à plusieurs reprises.
- Cliquez sur **Restore** — ou exécutez `leapmux automation restore <automation>` — pour restaurer une version antérieure ou une automatisation supprimée.
- Cliquez sur **Show Source** pour consulter le code source Markdown d’une instruction.
- **Acknowledge** ferme l’alerte et supprime les versions antérieures de la modification. Cliquez sur ce bouton pour conserver l’état actuel.

## Pages associées {#related}

- [Créer une automatisation](/docs/automations/create-an-automation/) : configurez les calendriers, les vérifications et les options d’exécution.
- [Fermer et supprimer des worktrees](/docs/workspace/close-and-delete-worktrees/) : comment la suppression manuelle d’un worktree se compare au nettoyage des automatisations.
- [Modèle de confiance](/docs/security/trust-model/) : ce que les agents peuvent ou ne peuvent pas faire avec les automatisations.
