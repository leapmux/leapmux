---
title: "Ce qui s’arrête et ce qui continue"
description: "Fenêtre, application ou session fermée, mise en veille : ce que deviennent agents, terminaux et messages en attente, et deux façons de garder les agents actifs."
type: docs
weight: 1
source_blob: 7b8598cad9b05c01810ba0322e901c4f21224ac8
---

Cette page indique quelles actions arrêtent vos agents et vos terminaux, ce que vous retrouvez ensuite et comment les garder actifs.

Les agents et les terminaux s’exécutent sur un ordinateur, et non dans la fenêtre qui les affiche. Ils continuent tant que LeapMux s’exécute sur cet ordinateur et que l’ordinateur n’est pas en veille. Par défaut, la fermeture de la fenêtre de LeapMux Desktop arrête aussi LeapMux. Vous pouvez [modifier ce comportement](#keep-agents-running-with-the-tray-icon).

## La fenêtre, l’application et l’ordinateur {#the-window-the-app-and-the-computer}

Ce tableau concerne les agents et les terminaux de l’ordinateur que vous avez devant vous. Dans les lignes relatives à LeapMux Desktop, l’application s’exécute en mode Solo, qui correspond à **Solo** sur son écran de démarrage.

| Ce qui se passe | Agents et terminaux | Ce que vous pouvez faire |
| --- | --- | --- |
| Vous fermez un navigateur web qui affiche LeapMux | Continuent de s’exécuter | |
| Vous fermez la fenêtre de LeapMux Desktop | S’arrêtent | Activez l’[icône de la zone de notification](#keep-agents-running-with-the-tray-icon) |
| Vous fermez la fenêtre alors que l’icône de la zone de notification est activée | Continuent de s’exécuter | |
| Vous quittez LeapMux Desktop, ou vous choisissez **Switch Mode…** | S’arrêtent | Utilisez le [service en arrière-plan](#keep-agents-running-with-leapmux-up) |
| L’ordinateur se met en veille | Restent suspendus jusqu’à la sortie de veille | [Empêchez la mise en veille de l’ordinateur](#when-the-computer-sleeps) |
| L’ordinateur perd sa connexion réseau | Continuent de s’exécuter, mais un agent ne peut pas joindre son modèle | Envoyez de nouveau votre message lorsque le réseau est rétabli |
| Vous fermez la session de l’ordinateur | S’arrêtent | Utilisez le service en arrière-plan et choisissez le démarrage avec le système |
| Vous redémarrez l’ordinateur | S’arrêtent | Laissez le service ou l’application démarrer automatiquement |
| Vous mettez à jour LeapMux | S’arrêtent, car LeapMux redémarre | Effectuez la mise à jour lorsqu’aucun agent ne travaille |

LeapMux Desktop demande confirmation avant de se fermer lorsqu’un agent travaille, qu’une commande s’exécute ou qu’une [discussion parallèle](/docs/agents/side-chats/) est encore en train de répondre. La boîte de dialogue répertorie les onglets dont le travail est en cours et les discussions parallèles, et **Quit Anyway** met fin à ce travail et aux réponses.

Les agents d’[une autre machine](#agents-on-another-machine) ne s’arrêtent pas lorsque, sur cet ordinateur, vous quittez LeapMux, fermez la session ou redémarrez.

## Actions dans LeapMux {#actions-in-leapmux}

| Action | Ce qui s’arrête | Comment continuer |
| --- | --- | --- |
| **Interrupt** | Le tour en cours. La file d’attente de l’agent est mise en pause. | Cliquez sur **Resume** au-dessus du composer |
| **Pause Queue** | Rien. Les nouveaux messages attendent. | Cliquez sur **Resume Queue** |
| Passer à un autre onglet ou à un autre espace de travail | Rien | |
| Fermer un onglet d’agent | L’agent | Choisissez **Reopen Closed Tab** dans le menu d’un onglet |
| Fermer un onglet de terminal | Le shell et ses commandes | Un onglet rouvert démarre un nouveau shell |
| Archiver un espace de travail | Tous les agents et tous les terminaux qu’il contient | Désarchivez-le, et ses agents redémarrent |
| Supprimer un espace de travail | Tous les agents et tous les terminaux qu’il contient, définitivement. Les fichiers restent sur le disque. | Vous ne pouvez pas annuler cette action |
| **Restart Worker…** | Tout ce qui s’exécute sur cette machine | Les agents redémarrent d’eux-mêmes |
| **Stop Worker…** | Tout ce qui s’exécute sur cette machine | [Démarrez de nouveau le Worker](/docs/machines/workers/#stop-or-restart-a-machine) |

Si la machine est hors ligne lorsque vous fermez un onglet, ou que vous archivez ou supprimez un espace de travail, les agents et les terminaux concernés s’arrêtent dès que la machine se reconnecte.

Lorsque vous fermez un onglet, LeapMux peut aussi vous demander ce que vous voulez faire de son worktree. Consultez la page [Fermer et supprimer des worktrees](/docs/workspace/close-and-delete-worktrees/).

## Ce que vous retrouvez après un arrêt {#what-comes-back-after-a-stop}

Lorsque LeapMux redémarre, il rétablit votre travail :

- **Espaces de travail et disposition :** vous retrouvez chaque espace de travail, chaque onglet et chaque division de tuile.
- **Agents :** chaque agent redémarre et poursuit la même conversation.
- **Tour interrompu :** LeapMux ne le répète pas, et il met en pause la file d’attente de cet agent. Cliquez sur **Resume** au-dessus du composer, puis envoyez un message comme « Reprenez là où vous vous êtes arrêté ».
- **Messages en attente :** ils restent dans la file d’attente de l’agent. Une file d’attente que vous avez mise en pause reste en pause.
- **Terminaux :** l’onglet affiche son dernier écran. Appuyez sur `Enter` pour démarrer un nouveau shell. LeapMux n’exécute pas de nouveau la commande précédente.
- **Onglets de navigateur :** l’onglet rouvre sa dernière adresse lorsque vous l’utilisez de nouveau. Ses autres pages et ses connexions aux sites sont perdues. Il en va de même lorsqu’aucun onglet de navigateur de cette machine n’est utilisé pendant 15 minutes. Consultez la page [Onglets de navigateur](/docs/workspace/browser/).
- **Automatisations :** les calendriers et les vérifications reprennent sur le Worker lorsqu’il redémarre. Le fait qu’une tâche planifiée manquée démarre une exécution dépend du paramètre **Missed** de l’automatisation. Consultez la page [Automatisations](/docs/automations/).
- **Fichiers :** un arrêt ne modifie aucun fichier. Le travail d’un agent reste dans son dossier ou dans son worktree.

LeapMux ne démarre pas un agent dont le dernier démarrage a échoué. L’onglet de l’agent affiche l’erreur. Consultez la page [Redémarrage, reprise et fork](/docs/agents/restart-and-fork/).

## Garder les agents actifs avec l’icône de la zone de notification {#keep-agents-running-with-the-tray-icon}

Choisissez cette solution si vous travaillez dans LeapMux Desktop et voulez pouvoir fermer sa fenêtre.

1. Ouvrez **Preferences → Desktop**.
2. Activez **Menu bar icon** sous macOS, ou **Tray icon** sous Windows et Linux.
3. Vérifiez que **When you close the window** a pour valeur **Hide to the menu bar** ou **Hide to the tray**. Il s’agit de la valeur par défaut.
4. Fermez la fenêtre. L’icône de LeapMux reste dans la barre des menus ou dans la zone de notification, et vos agents continuent de s’exécuter.

Pour rouvrir la fenêtre, ouvrez le menu de l’icône et choisissez **Show LeapMux**. Sous Windows, un clic sur l’icône ouvre aussi la fenêtre. **Quit LeapMux**, dans le même menu, arrête vos agents.

Pour démarrer LeapMux lorsque vous ouvrez une session sur l’ordinateur, activez aussi **Start at login**.

Sous Linux, l’icône de la zone de notification nécessite la bibliothèque `libayatana-appindicator3`. Sans elle, la fermeture de la fenêtre arrête tout de même LeapMux.

## Garder les agents actifs avec `leapmux up` {#keep-agents-running-with-leapmux-up}

Choisissez cette solution si les agents doivent s’exécuter sans application ouverte, par exemple lorsque vous travaillez dans un navigateur web, sur un téléphone ou en ligne de commande. `leapmux up` exécute LeapMux en tant que service en arrière-plan de votre système d’exploitation. La commande `leapmux` est nécessaire. Consultez la page [Installer LeapMux](/docs/getting-started/installation/).

1. Quittez LeapMux Desktop. L’application en mode Solo et le service utilisent les mêmes données : un seul des deux peut donc s’exécuter à la fois. Si l’application est ouverte, `leapmux up` échoue avec le message « the data directory is in use by another instance ».
2. Démarrez le service :

   ```bash
   leapmux up
   ```

3. Choisissez à quel moment LeapMux démarre :
   - `1` démarre LeapMux lorsque vous ouvrez une session. Il s’arrête lorsque vous fermez la session de l’ordinateur.
   - `2` démarre LeapMux avec l’ordinateur. Il continue de s’exécuter même si personne n’a ouvert de session. Sous macOS et Linux, LeapMux demande votre mot de passe `sudo`. Sur une machine Linux sans bureau graphique, seul ce choix fonctionne.
4. Saisissez `y` pour appliquer la configuration. Sous Windows, LeapMux demande aussi le mot de passe de votre compte Windows.
5. Ouvrez `http://127.0.0.1:4327` dans un navigateur web. Lors de la première visite, définissez un mot de passe pour le compte `solo`. Vous voyez les mêmes espaces de travail que dans l’application.

Pour utiliser LeapMux Desktop avec ce service, ouvrez l’application. Elle peut d’abord afficher une erreur, car elle essaie de démarrer LeapMux elle-même. Sur l’écran de démarrage, choisissez **Distributed**, saisissez `http://127.0.0.1:4327`, puis cliquez sur **Connect**. Cliquez ensuite sur **Sign In with Your Browser** et connectez-vous avec le compte `solo`. Vous pouvez désormais quitter l’application à tout moment, et les agents continuent de s’exécuter.

Pour revenir à l’application seule, exécutez ces commandes. Ouvrez ensuite l’application, puis choisissez **Solo** sur l’écran de démarrage.

```bash
leapmux down
leapmux daemon solo disable
```

Le service ne redémarre pas de lui-même après un plantage. La page [Exécuter en tant que service](/docs/self-hosting/services/) explique en détail l’état, les journaux et le démarrage.

## Lorsque l’ordinateur se met en veille {#when-the-computer-sleeps}

Un ordinateur en veille suspend ses agents et ses commandes. Ils reprennent lorsque l’ordinateur sort de veille. Un tour peut se terminer par une erreur, car la connexion au modèle a été rompue pendant la veille. Envoyez alors de nouveau votre message.

LeapMux empêche la mise en veille de l’ordinateur dans ces cas :

- **Un agent travaille :** pendant un tour, et tant qu’un sous-agent ou une commande en arrière-plan de l’agent s’exécute. Cela vaut aussi pour un long build qui n’affiche rien.
- **Un terminal est actif :** pendant qu’un programme y écrit quelque chose, ou pendant que vous saisissez du texte.
- **Quelqu’un utilise le bureau de l’ordinateur :** pendant que ce bureau est affiché à l’écran d’un observateur dans un [onglet Computer](/docs/workspace/computer/), pendant que vous l’enregistrez ou pendant qu’un agent y agit.

Environ une minute après la fin de la dernière de ces activités, l’ordinateur peut de nouveau se mettre en veille.

{{< callout type="info" >}}
LeapMux ne fixe aucune limite de temps. Une commande en arrière-plan qui ne se termine jamais, comme un serveur de développement, empêche l’ordinateur de se mettre en veille jusqu’à ce qu’elle s’arrête. Il en va de même pour un tour qui reste bloqué. Arrêtez cette commande ou ce tour avant de laisser un ordinateur portable fonctionner sur batterie.
{{< /callout >}}

L’ordinateur peut tout de même se mettre en veille dans ces cas :

- Vous rabattez l’écran, ou vous mettez vous-même l’ordinateur en veille.
- Un agent attend votre réponse. Pendant qu’un sous-agent attend, l’ordinateur peut aussi se mettre en veille entre les messages des autres sous-agents.
- Un message planifié ou une nouvelle tentative automatique attend le moment prévu.
- La seule activité en cours est une [discussion parallèle](/docs/agents/side-chats/) qui répond à une question.
- Une commande dans un terminal n’écrit rien pendant une minute.
- L’ordinateur fonctionne sous Linux sans systemd, ou avec le bureau GNOME. GNOME décide lui-même de la mise en veille.
- Un ordinateur portable Windows fonctionne sur batterie. De nombreux ordinateurs portables se mettent alors en veille peu après le délai défini dans les paramètres d’alimentation, même si un agent travaille.

Si le travail doit continuer dans un tel cas, modifiez les paramètres d’alimentation de l’ordinateur, ou exécutez les agents sur une machine qui ne se met pas en veille.

## Agents sur une autre machine {#agents-on-another-machine}

Un agent qui s’exécute sur une autre machine ne dépend pas de votre ordinateur.

| Mode de connexion de la machine | Lorsque votre ordinateur se met en veille ou que LeapMux s’arrête |
| --- | --- |
| [Via SSH](/docs/machines/ssh-hosts/) | Ses agents continuent de s’exécuter. Vous y accédez de nouveau lorsque votre ordinateur se reconnecte. |
| [Avec sa propre connexion à un Hub](/docs/machines/outbound-worker/) | Ses agents continuent de s’exécuter. Si le Hub se trouve sur un serveur, vous pouvez toujours accéder à ces agents depuis n’importe quel autre appareil. |

## Pages associées {#related}

- [Utiliser un téléphone ou un autre ordinateur](/docs/machines/phone-and-other-devices/) : suivez vos agents pendant qu’ils travaillent.
- [File d’attente, envois planifiés et réorientation](/docs/agents/input-queue/) : ce qu’il advient d’un message en attente.
- [Dépannage](/docs/troubleshooting/) : un agent ou un onglet ne réapparaît pas.
