---
title: "Redémarrage, reprise et fork"
description: "Redémarrez un agent après une mise à jour ou une nouvelle authentification, reprenez une session, créez un fork et dépannez un agent qui ne démarre pas."
type: docs
weight: 6
source_blob: 5989879c168e70379886a66919cce6e0e292e339
---

Cette page explique comment charger une nouvelle version d’un agent, comment poursuivre une ancienne conversation et comment explorer une seconde piste à partir de la même conversation.

| Votre objectif | Procédure | Résultat |
| --- | --- | --- |
| Charger une nouvelle version, une nouvelle authentification ou une configuration MCP modifiée | [Redémarrez l’agent](#restart-an-agent) | Le même onglet et la même conversation |
| Poursuivre une conversation qui n’a plus d’onglet | [Reprenez la session](#resume-an-old-session) | Un nouvel onglet avec l’ancienne conversation |
| Explorer une autre piste et conserver la première | [Créez un fork](#fork-a-conversation) | Un nouvel onglet avec une copie de la conversation |
| Oublier la conversation et recommencer | Envoyez `/clear` | Le même onglet avec un contexte vide |

LeapMux reprend aussi de lui-même les conversations des agents. Lorsqu’il redémarre après un arrêt, chaque onglet d’agent affiche sa discussion, et l’agent poursuit sa conversation à votre prochain message — sauf pour l’agent d’une [exécution d’automatisation](/docs/automations/runs/) terminée, que LeapMux ne reprend pas automatiquement. La page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) explique ce qui arrête un agent.

## Redémarrer un agent {#restart-an-agent}

Un redémarrage met fin au programme de l’agent et le relance dans le même onglet. Le tour et le travail en arrière-plan de l’agent s’arrêtent. L’onglet conserve sa place, ses dossiers, ses paramètres, sa discussion, son brouillon et sa file d’attente.

1. Faites un clic droit sur l’onglet, ou ouvrez le menu **+** du composer, puis choisissez **Restart Agent…**. Une boîte de dialogue s’ouvre, avec **This tab** sélectionné.
2. Cliquez sur **Restart Tab**. Si l’agent est occupé, la boîte de dialogue l’indique, et le bouton devient **Stop Work and Restart**. Cliquez sur **Cancel** pour laisser l’agent terminer d’abord.

LeapMux demande à l’agent de reprendre sa conversation. Certains agents ne vérifient si c’est possible que lorsque vous envoyez le message suivant.

Un onglet Hermes affiche plutôt **Restart Hermes Gateway…**, car tous les onglets Hermes utilisent un même service en arrière-plan. Consultez la page [Redémarrer la passerelle Hermes](/docs/agents/hermes-gateway/).

Mettez un agent à jour lorsqu’il est inactif, car une mise à jour peut remplacer un programme qu’une conversation utilise. LeapMux désactive les mises à jour automatiques de certains agents pendant que ceux-ci s’exécutent, et la [page de l’agent](/agents/) l’indique. Les autres agents peuvent se mettre à jour à tout moment.

### Redémarrer plusieurs agents {#restart-several-agents}

Dans la boîte de dialogue, choisissez **This Worker** pour tous les onglets du même agent sur cette machine, ou **All Workers** pour toutes vos machines. Un Worker est le programme qui exécute vos agents sur une machine. Ensuite :

1. Ouvrez **View Affected Tabs** et décochez la case de chaque onglet que vous ne voulez pas redémarrer.
2. Cliquez sur le bouton qui indique le nombre d’onglets, comme **Restart 3 Tabs**, ou sur **Stop Work and Restart**.
3. Lorsqu’un message propose **View Results**, cliquez dessus pour voir le résultat de chaque onglet.

La boîte de dialogue répertorie uniquement les agents du même type. Elle exclut les espaces de travail archivés et les machines hors ligne. Elle exclut aussi les sous-agents, car un sous-agent s’exécute dans le programme de son agent principal.

Depuis la ligne de commande, indiquez les agents que vous voulez redémarrer :

```sh
leapmux agent restart <agent> <agent>
```

La commande refuse un agent occupé, sauf si vous ajoutez `--allow-busy`. Elle redémarre les agents l’un après l’autre et s’arrête au premier échec. L’erreur indique alors quels agents ont redémarré et lesquels n’ont pas redémarré.

## Changer d’agent dans le même onglet {#switch-agents-with-failover}

Ouvrez le menu de l’onglet de l’agent et choisissez **Failover to Another Agent…**. Choisissez le nouvel agent, ajoutez une note de passation si nécessaire, puis cliquez sur **Fail Over**. Si un tour échoue, **Failover…** apparaît aussi au-dessus du composer.

LeapMux démarre l’agent de remplacement avant d’arrêter l’agent de l’ancien fournisseur. Le nouvel agent conserve la tuile, le worktree, le rôle et les messages transférables de la file d’attente. Les entrées liées à une approbation ou à une question dans la session native de l’ancien fournisseur restent associées à la tentative précédente. LeapMux signale que ces entrées n’ont pas été livrées.

Ouvrez **Info** et cliquez sur **Previous Attempt** pour lire l’historique de la discussion précédente. Cliquez sur **Open in Tab** pour afficher cet historique en lecture seule à côté de l’agent de remplacement. Si vous fermez l’historique, l’agent de remplacement continue de fonctionner. Une recherche d’onglet par l’ancien identifiant de l’agent renvoie l’agent de remplacement tant que LeapMux conserve le lien. Un fork crée un onglet distinct avec sa propre session.

{{< screenshot src="agent-failover" alt="Boîte de dialogue Failover to Another Agent avec l’onglet actuel, les options de remplacement, la note de passation et le bouton Fail Over." >}}

Pour changer de fournisseur en ligne de commande, exécutez `leapmux agent failover <agent> --provider codex`.

## Reprendre une ancienne session {#resume-an-old-session}

Une session est une conversation conservée dans les fichiers de l’agent. Vous pouvez poursuivre une session que vous avez fermée dans LeapMux, mais aussi une session que vous avez démarrée dans un terminal.

1. [Ouvrez le lanceur](/docs/agents/start-an-agent/), puis choisissez la machine, le dossier et l’agent de l’ancienne session.
2. Cliquez sur **Options** au-dessus de la zone de saisie.
3. Sous **Resume an existing session**, sélectionnez la session. La liste affiche le titre et l’ancienneté des dernières sessions de ce dossier.
4. Saisissez un message et cliquez sur **Send**, ou cliquez sur **Open Without Sending**.

Si la session provient d’un terminal, quittez l’agent dans ce terminal avant de la reprendre. Deux programmes qui utilisent la même session peuvent l’endommager. La nouvelle discussion peut commencer sans les anciens messages, mais l’agent s’en souvient.

La liste contient au maximum les 50 sessions les plus récentes, et elle exclut toute session qu’un onglet ouvert utilise. Pour une autre session, choisissez **Enter a session ID…**. Lorsque LeapMux ne trouve aucune session, il affiche un champ pour l’ID, sans liste. Pour un agent qui conserve chaque session dans un fichier, comme Pi, vous pouvez aussi saisir le chemin du fichier.

Une session reprise ne démarre pas toujours dans le mode d’un nouvel agent. Claude Code démarre dans le mode **Default**, qui demande votre accord plus souvent que **Auto Mode**. Vérifiez le mode sous le composer.

## Créer un fork d’une conversation {#fork-a-conversation}

Un fork ouvre un second agent qui connaît la même conversation. Ensuite, les deux agents sont indépendants.

1. Attendez que l’agent termine son tour.
2. Faites un clic droit sur son onglet et choisissez **Fork Agent…**. Le lanceur s’ouvre avec les paramètres de l’agent.
3. Choisissez ce que vous voulez copier :
   - **Conversation history** copie la conversation et les paramètres. Le fork s’exécute sur la même machine.
   - **Settings only** copie l’agent, le modèle, les options et le dossier, et commence une conversation vide. Vous pouvez aussi faire ce choix lorsque l’agent est occupé, et pour une autre machine.
4. Pour donner au fork ses propres fichiers, cliquez sur le bouton qui indique le mode Git et choisissez **Create New Worktree**.
5. Saisissez le premier message et envoyez-le.

Le fork conserve le contexte et le [rôle](/docs/workspace/shared-memory/#give-an-agent-a-role) de l’agent, et il peut utiliser le cache de prompts de son service de modèle. Il ne reprend pas les dossiers que vous avez ajoutés au premier agent. Ajoutez-les de nouveau dans le lanceur.

Certains agents ne peuvent copier une conversation que dans le même dossier. Le lanceur l’indique lorsque vous choisissez un autre dossier ou un nouveau worktree. Pour y démarrer un agent, choisissez **Settings only**.

Depuis la ligne de commande :

```sh
leapmux agent fork <agent> "Try it with a queue" --worktree try-queue
leapmux agent fork <agent> --fresh --title reviewer
```

La première commande copie la conversation dans un nouveau worktree. `--fresh` copie uniquement les paramètres. Consultez [`leapmux agent fork`](/docs/reference/commands/agents/#leapmux-agent-fork).

## En cas de problème {#if-something-goes-wrong}

### L’agent ne démarre pas {#the-agent-does-not-start}

L’onglet affiche le nom de l’agent et « failed to start » (échec du démarrage), avec l’erreur.

1. Lisez l’erreur. Elle indique souvent que le programme est introuvable, ou que l’agent a besoin d’une authentification.
2. Corrigez le problème sur la machine qui exécute l’agent.
3. Cliquez sur **Restart Agent…** sous l’erreur.

Si l’agent ne peut pas reprendre sa conversation, LeapMux conserve la discussion et ne la remplace pas par une session vide. Envoyez `/clear` lorsque vous voulez démarrer une nouvelle session dans le même onglet. La page [Résoudre les problèmes d’agents et de terminaux](/docs/troubleshooting/agents-and-terminals/) vous aide lorsque vous ne trouvez pas la cause.

Si l’onglet affiche **Review Instructions**, l’agent a besoin d’une réponse de votre part avant de démarrer.

### L’agent fonctionne, mais il ne lit pas vos messages {#the-agent-runs-but-it-does-not-read-your-messages}

Un échec du démarrage met la file d’attente en pause. Vérifiez les messages en attente, puis cliquez sur **Resume** au-dessus du composer. Une pause que vous avez vous-même activée est aussi conservée après un redémarrage. Lorsque le résultat d’un redémarrage indique que la file d’attente d’un sous-agent reste en pause, ouvrez l’onglet de ce sous-agent pour y cliquer sur **Resume**. Consultez la section [Mettre la file d’attente en pause et la reprendre](/docs/agents/input-queue/#pause-and-resume-the-queue).

### Tous les onglets n’ont pas été redémarrés {#the-restart-did-not-reach-every-tab}

| Résultat | Que faire |
| --- | --- |
| **Skipped** | L’onglet a changé après la vérification. Lancez de nouveau le redémarrage. |
| **Refused** | LeapMux n’a pas redémarré cet onglet, par exemple parce qu’il n’a pas pu joindre la machine. Le texte sous le résultat en donne la raison. |
| **Failed** | Ouvrez l’onglet et lisez l’erreur. |
| **Unconfirmed** | LeapMux ne connaît pas le résultat, par exemple parce que la connexion a pris fin. Vérifiez d’abord cet onglet, car le redémarrage peut encore avoir lieu. |
| **Not attempted** | LeapMux a interrompu l’opération après un résultat non confirmé. Lancez de nouveau le redémarrage pour ces onglets. |

Dans la boîte de dialogue, **Retry Checks** recherche de nouveau les onglets que LeapMux n’a pas pu vérifier. Vous pouvez aussi redémarrer les autres onglets sans ceux-ci.

## Pages associées {#related}

- [Démarrer un agent](/docs/agents/start-an-agent/) : le lanceur et ses options.
- [File d’attente, envois planifiés et réorientation](/docs/agents/input-queue/) : ce que deviennent les messages en attente.
- [Vos machines (Workers)](/docs/machines/workers/) : redémarrez tout sur une machine, et pas seulement un agent.
