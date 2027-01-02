---
title: "File d’attente, envois planifiés et réorientation"
description: "Envoyez des messages pendant qu’un agent travaille : dans le tour en cours, en file d’attente ou à une heure planifiée. Gérez aussi les pauses et les échecs."
type: docs
weight: 4
source_blob: bed94fbad8663cf38277a3f72bdc54e476c7af6a
---

Vous pouvez envoyer des messages à un agent pendant qu’il travaille. Cette page explique à quel moment l’agent les lit, et comment modifier ce comportement.

| Quand l’agent doit lire le message | Procédure |
| --- | --- |
| Maintenant, pendant le tour en cours | Appuyez sur `⌘Enter` / `Ctrl+Enter`, ou cliquez sur **Send** |
| Après la fin du tour | Appuyez sur `⌥⌘Enter` / `Ctrl+Alt+Enter` |
| À une heure précise | Cliquez sur le bouton calendrier à côté de **Send** |
| Pas avant que vous ne l’autorisiez | Cliquez sur **Pause Queue** |

Ce sont les raccourcis par défaut. La page [Raccourcis clavier](/docs/preferences/keyboard-shortcuts/) indique les raccourcis à utiliser lorsque vous modifiez les paramètres du composer.

## Envoyer un message pendant que l’agent travaille {#send-a-message-while-the-agent-works}

{{< video-clip src="input-queue-steering" alt="Un message de suivi rejoint la file d’attente pendant que l’agent travaille, remonte dans la liste, est modifié, puis entre dans le tour en cours avec Steer" caption="Placez un message dans la file d’attente, remontez-le, modifiez-le, puis envoyez-le dans le tour en cours." >}}

*Réorienter* l’agent consiste à insérer un message dans le tour en cours. L’agent lit ce message à sa prochaine étape et ne perd pas son travail. Réorientez l’agent pour le corriger ou pour ajouter une précision.

La *file d’attente des messages* est la liste des messages en attente. Le premier message démarre un nouveau tour lorsque le tour précédent est terminé et qu’aucune tâche en arrière-plan de l’agent n’est en cours. Utilisez la file d’attente pour la tâche suivante.

1. Saisissez votre message pendant que l’agent travaille.
2. Pour réorienter l’agent, appuyez sur `⌘Enter` / `Ctrl+Enter`. Le message apparaît dans la discussion.
3. Si vous préférez placer le message dans la file d’attente, appuyez sur `⌥⌘Enter` / `Ctrl+Alt+Enter`. Le message apparaît dans la liste au-dessus du composer, avec la mention **Queued**.

Dans le menu **+** du composer, **Send and Steer** permute les deux combinaisons de touches. Lorsque vous désactivez cette option, `⌘Enter` / `Ctrl+Enter` place le message dans la file d’attente, et la combinaison avec `⌥` / `Alt` réoriente l’agent.

LeapMux conserve la file d’attente sur la machine de l’agent. Les messages restent en place lorsque vous rechargez la page, que vous ouvrez LeapMux sur un autre appareil ou que vous redémarrez LeapMux.

Depuis la ligne de commande, `leapmux agent send` insère le message dans le tour en cours, comme le fait `⌘Enter` / `Ctrl+Enter` par défaut dans l’application. Si l’agent ne peut pas recevoir le message à ce moment-là, le message attend dans la file d’attente. La sortie en indique alors la raison et donne la commande qui permet à l’agent de le recevoir plus tôt.

Ces options modifient la remise du message :

- `--queue` place le message dans la file d’attente : l’agent le lit après le tour en cours.
- `--at +10m` planifie le message.
- `--steer` échoue si le tour en cours ne peut pas recevoir le message. Le message attend alors dans la file d’attente.
- `--preempt` interrompt le tour en cours, puis envoie ce message avant tous les autres. Cette option fonctionne avec tous les agents, et le travail que le tour n’a pas terminé est perdu.

Avec `--wait`, la commande attend la réponse à votre message. Ce message est placé dans la file d’attente, sauf si vous ajoutez `--steer` ou `--preempt`.

## Modifier les messages en attente {#change-the-messages-that-wait}

{{< screenshot src="input-queue" alt="Trois messages en attente au-dessus du composer. Deux d’entre eux ont les boutons Move Up, Move Down, Edit, Delete et Steer. Le troisième est planifié et affiche sa date et son heure. Le composer affiche Pause Queue, Interrupt, le bouton calendrier et Send" caption="La file d’attente des messages au-dessus du composer. Le dernier message est planifié." >}}

Chaque message de la file d’attente comporte les boutons suivants :

| Bouton | Effet |
| --- | --- |
| **Steer** | Insère le message dans le tour en cours. |
| **Move Up**, **Move Down** | Change l’ordre. Vous pouvez aussi faire glisser le message. |
| **Edit** | Remet le message dans le composer, où vous modifiez son texte ou son heure d’envoi. |
| **Take Over** | Remplace **Edit** lorsqu’un message de la file d’attente se trouve déjà dans un composer, par exemple sur un autre appareil. |
| **Delete** | Supprime le message. Cliquez sur ce bouton, puis cliquez de nouveau dessus pour confirmer. |

Lorsque le composer est vide, `⌘Enter` / `Ctrl+Enter` envoie dans le tour en cours le premier message que l’agent peut recevoir. Si la file d’attente est en pause, cette combinaison la relance d’abord. Si le message affiche **Preempt** et non **Steer**, la combinaison a le même effet que **Preempt**. Consultez la section [Le message affiche Preempt et non Steer](#the-message-shows-preempt-and-not-steer).

Si un agent abandonne un message envoyé dans le tour en cours avant de l’avoir lu, par exemple après une interruption, LeapMux replace ce message dans la file d’attente et l’indique dans la discussion.

## Planifier un message {#schedule-a-message}

1. Saisissez le message, puis cliquez sur le bouton calendrier à côté de **Send** (**Schedule Send**).
2. Choisissez une date et une heure, puis cliquez sur **Schedule**.
3. Cliquez sur **Send**.

{{< screenshot src="schedule-send-popover" alt="Une fenêtre contextuelle avec le champ Send not earlier than, une date et une heure, et les boutons Clear Schedule, Cancel et Schedule" caption="L’heure est exprimée dans le fuseau horaire de votre navigateur." >}}

Le message attend dans la file d’attente jusqu’à cette heure. Il rejoint ensuite les autres messages en attente : un tour encore en cours se termine donc d’abord. La machine de l’agent doit être allumée. Si elle est éteinte à ce moment-là, le message part lorsque LeapMux s’y exécute de nouveau.

## Mettre la file d’attente en pause et la reprendre {#pause-and-resume-the-queue}

Cliquez sur **Pause Queue** lorsque vous voulez préparer des messages sans les envoyer. Le tour en cours continue, le bouton **Send** affiche **Queue**, et tous les nouveaux messages attendent. **Resume Queue** relance la file d’attente.

LeapMux met la file d’attente en pause de lui-même dans les cas suivants, et une note au-dessus du composer en donne la raison :

- Vous ou un autre agent avez interrompu l’agent.
- L’agent s’est arrêté.
- LeapMux a redémarré pendant que l’agent travaillait, par exemple pour une mise à jour.
- Un message n’est pas parvenu à l’agent, ou ne lui est peut-être pas parvenu.
- L’agent a besoin d’une nouvelle authentification. Consultez la section [Rétablir l’authentification](#recover-a-login).
- Une [exécution d’automatisation](/docs/automations/runs/) s’est terminée. Un message d’un autre agent y attend jusqu’à ce que vous repreniez vous-même la file d’attente.

Lisez la raison, vérifiez les messages en attente, puis cliquez sur **Resume** dans la note.

## Nouvelles tentatives automatiques {#automatic-retries}

LeapMux peut demander à un agent de continuer après une erreur. Cette demande apparaît sous la forme d’un message planifié dans la file d’attente :

- **Auto-retry (usage limit) :** l’agent a atteint la limite de votre forfait et a indiqué le moment où cette limite est réinitialisée. Le message part peu après ce moment.
- **Auto-retry (server error) :** une erreur temporaire du service du modèle a mis fin au tour. Le message part au bout de 10 secondes environ. Après d’autres erreurs, LeapMux attend plus longtemps, jusqu’à 3 minutes environ.

Vous pouvez modifier ou supprimer un tel message comme vos propres messages. Un tour qui réussit le supprime. LeapMux ne limite pas le nombre de nouvelles tentatives. Supprimez le message lorsque vous ne voulez pas que l’agent continue.

## Messages d’autres agents {#messages-from-other-agents}

Un autre agent peut envoyer un message avec `leapmux agent send`. La discussion et la file d’attente affichent l’icône et le titre de l’onglet qui l’a envoyé. Vous pouvez déplacer un tel message, l’envoyer dans le tour en cours et le supprimer, mais vous ne pouvez pas le modifier. Un message qui commence par `/` s’exécute comme une commande, tout comme vos propres messages.

## En cas de problème {#if-something-goes-wrong}

### Un message n’est pas parvenu à l’agent {#a-message-did-not-reach-the-agent}

Le message affiche **Failed** ou **Delivery uncertain**, et les messages qui le suivent attendent. Lisez l’erreur dans le message. Cliquez ensuite sur **Retry** (la flèche circulaire), ou supprimez le message.

**Delivery uncertain** signifie que l’agent a peut-être reçu le message. Consultez d’abord la discussion, car une nouvelle tentative peut envoyer le message une seconde fois. LeapMux vous demande de confirmer une telle tentative.

### Un message avec un fichier attend, bien que vous l’ayez envoyé dans le tour en cours {#a-message-with-a-file-waits-although-you-steered-it}

Les agents suivants n’acceptent que certains types de fichiers pendant un tour. Un message qui contient un autre type de fichier attend le tour suivant.

- Claude Code, Grok Build, ZCode et Hermes acceptent les fichiers texte et les images.
- Command Code accepte uniquement les fichiers texte.

Pour ZCode et Hermes, lorsque vous envoyez une image dans le tour en cours, LeapMux l’enregistre dans `.leapmux/uploads/`, à la racine du worktree Git ou, en dehors de Git, dans le répertoire de travail. L’agent lit ensuite le fichier.

### Le message affiche Preempt et non Steer {#the-message-shows-preempt-and-not-steer}

L’agent ne peut momentanément pas recevoir de message pendant son tour, par exemple lorsque GitHub Copilot compacte son contexte. Votre message attend dans la file d’attente. **Preempt** en fait le prochain message que l’agent lira :

- **Pendant un tour :** LeapMux interrompt le tour. Le travail que le tour n’a pas terminé est perdu.
- **Pendant que l’agent compacte son contexte :** LeapMux n’interrompt pas le compactage. Le message affiche **Next, waiting for the compaction to end**. Lorsque le compactage se termine et que le tour continue, LeapMux interrompt le tour.

Pour annuler une préemption en attente, modifiez ou supprimez le message, ou mettez la file d’attente en pause. Lorsque vous lancez une préemption avec un autre message, celui-ci prend la place du premier. Si l’agent n’a pas encore lu un message envoyé dans le tour en cours, il peut lire ce message d’abord.

Deux combinaisons de touches ont le même effet que **Preempt** :

- **Lorsque le composer est vide :** `⌘Enter` / `Ctrl+Enter`. Cette combinaison agit sur le premier message qui affiche **Preempt**.
- **Lorsque le composer contient du texte :** `⌥⌘Enter` / `Ctrl+Alt+Enter`, mais uniquement lorsque **Send and Steer** est désactivé. Cette combinaison envoie votre texte et lance la préemption avec celui-ci.

### Rétablir l’authentification {#recover-a-login}

Lorsque Codex a besoin d’une nouvelle authentification, sa file d’attente s’arrête, et une note au-dessus du composer propose **Recover Login**.

1. Connectez-vous de nouveau à votre compte Codex sur la machine qui exécute l’agent.
2. Cliquez sur **Recover Login** dans la note. Une boîte de dialogue s’ouvre, avec **This tab** sélectionné. Pour inclure tous les onglets Codex de cette machine qui ont besoin de la nouvelle authentification, sélectionnez **This Worker**. Pour toutes vos machines, sélectionnez **All Workers**.
3. Cliquez sur **Recover Login** dans la boîte de dialogue. Cette action arrête le travail encore en cours dans ces onglets et redémarre l’agent avec la nouvelle authentification.

La file d’attente reprend ensuite, sauf si vous l’avez vous-même mise en pause. Un message qui avait échoué auparavant attend que vous cliquiez sur **Retry**.

### La file d’attente n’accepte plus de messages {#the-queue-takes-no-more-messages}

Une file d’attente contient au maximum 100 messages et 100 Mio de fichiers. Supprimez un message, ou attendez que l’agent en lise un.

## Pages associées {#related}

- [Discuter avec un agent](/docs/agents/chat/) : joignez des fichiers et arrêtez un tour.
- [Redémarrage, reprise et fork](/docs/agents/restart-and-fork/) : l’effet d’un redémarrage sur la file d’attente.
- [Attendre un agent dans un script](/docs/cli/waits-and-events/) : envoyez un message et lisez la réponse depuis la ligne de commande.
- [`leapmux agent queue`](/docs/reference/commands/agents/#leapmux-agent-queue) : lisez et modifiez la file d’attente depuis la ligne de commande.
