---
title: "Autorisations et approbations"
description: "Découvrez ce qu’un nouvel agent fait sans votre accord, réglez la fréquence de ses demandes et répondez à ses demandes d’approbation, questions et plans."
type: docs
weight: 4
source_blob: 746d53e5fa7095ee148db21da6410820d50881a9
---

Un agent vous demande votre accord avant d’effectuer une action que son mode d’autorisation ne permet pas. Cette page explique ce qu’un nouvel agent fait sans demander votre accord, comment changer ce comportement et comment répondre à l’agent.

{{< callout type="warning" >}}
Un worktree sépare les fichiers. Ce n’est pas une sandbox. Un agent s’exécute avec votre compte du système d’exploitation. Lorsqu’il ne demande pas votre accord et qu’il n’a pas sa propre sandbox, il peut lire, modifier et envoyer tout ce que vous pouvez vous-même lire, modifier et envoyer.
{{< /callout >}}

## Ce qu’un nouvel agent peut faire {#what-a-new-agent-can-do}

Un nouvel agent démarre dans l’un des modes suivants, sauf si vous en choisissez un autre. LeapMux ne sélectionne jamais **Bypass permissions** de lui-même. Deux agents travaillent tout de même sans demander votre accord : Pi toujours, et OpenCode jusqu’à ce que vous régliez **Permissions** sur **Ask Before Changes** ou que vous écriviez des règles qui demandent votre accord.

{{< agent-start-modes >}}

Si votre installation de Claude Code ou de GitHub Copilot refuse le mode indiqué dans ce tableau, l’agent démarre avec **Default** ou **Manual**, qui demandent votre accord plus souvent. Une [session reprise](/docs/agents/restart-and-fork/#resume-an-old-session) peut aussi démarrer dans un autre mode.

## Choisir la fréquence des demandes de l’agent {#choose-how-much-the-agent-asks}

Chaque agent donne ses propres noms à ses modes. LeapMux ajoute deux raccourcis qui portent le même nom pour tous les agents dotés d’un tel mode : **Smart permissions** et **Bypass permissions**.

| Choix | Ce qui s’exécute sans demander votre accord | Quand l’utiliser |
| --- | --- | --- |
| Un mode qui demande votre accord, comme **Default** ou **Manual** | Ce que les règles de l’agent autorisent | Vous voulez voir chaque action risquée. |
| **Smart permissions** | Ce qu’une vérification de sécurité intégrée à l’agent juge sans danger | Vous voulez moins de demandes. |
| **Bypass permissions** | Tout | L’agent travaille dans un conteneur ou sur une machine que vous pouvez vous permettre de perdre. |
| Mode Plan | La lecture de fichiers et la rédaction d’un plan | Vous voulez voir le plan avant que l’agent ne modifie des fichiers. |

- Certains agents ne proposent pas **Smart permissions**. La [matrice des fonctionnalités](/docs/reference/agent-feature-matrix/#feature-smart-permissions-shortcut) indique ceux qui proposent ce mode. La vérification fait partie de l’agent. Elle utilise souvent un modèle, qui peut se tromper et consommer des tokens.
- **Bypass permissions** est disponible pour tous les agents, sauf Pi. Certains agents appliquent tout de même leurs propres règles de refus.
- Le mode Plan n’est pas disponible pour Muse Code et Oh My Pi. Dans Antigravity CLI, il ne bloque pas les modifications de fichiers.

{{< callout type="warning" >}}
**Bypass permissions** reste actif jusqu’à ce que vous quittiez ce mode. L’agent peut alors supprimer des fichiers et exécuter n’importe quelle commande sans demander votre accord.
{{< /callout >}}

### Changer de mode {#change-the-mode}

- **Avant le démarrage :** sélectionnez le mode sous la zone de saisie du lanceur. Si vous n’y voyez aucun mode, ouvrez **More Agent Options** (**…**). Ce menu contient aussi **Smart permissions** et **Bypass permissions**.
- **Pendant une session :** sélectionnez le mode dans la barre d’état située sous le composer, ou ouvrez le menu **+**.
- **Mode Plan :** sélectionnez-le comme les autres modes, ou appuyez sur `Shift+Tab` dans le composer. Cette combinaison ne fonctionne pas pour Qoder CLI, Hermes et Pi. Pour Hermes, saisissez `/plan` suivi de la tâche. Pi a besoin d’une [extension](/agents/pi/) pour sa commande `/plan`.

Pour certains agents, le mode indique seulement la façon dont l’agent travaille, et un second paramètre détermine quand il demande votre accord. Le [tableau des modes de démarrage](#what-a-new-agent-can-do) affiche ce paramètre après le mode, comme **Approvals** pour Grok Build. Vous le trouvez sous **…** dans le lanceur, et dans le menu **+** pendant une session. La barre d’état affiche uniquement le mode : elle ne vous indique donc pas si **Bypass permissions** est actif pour un tel agent.

Pour quitter **Bypass permissions**, modifiez le paramètre qui détermine quand l’agent demande votre accord. Pour la plupart des agents, il s’agit du mode. Pour un agent doté d’un second paramètre, il ne suffit pas de changer de mode : modifiez le second paramètre. Dans Codex, modifiez **Approval Policy** et aussi **Permissions**.

## Répondre à une demande d’approbation {#answer-an-approval-prompt}

La demande **Permission required** apparaît au-dessus du composer, avec la commande ou la modification que l’agent veut effectuer. L’agent attend votre réponse.

- Pour autoriser l’action, cliquez sur **Allow**. Si la demande propose **Once**, **Session** ou une durée plus longue, sélectionnez d’abord la durée de validité de votre approbation. L’agent peut enregistrer une approbation plus longue sous forme de règle dans sa propre configuration.
- Pour refuser l’action, cliquez sur **Deny**. L’agent continue sans l’effectuer.
- Pour refuser l’action et en donner la raison, saisissez la raison dans le composer, puis cliquez sur **Send Feedback**.
- Si vous préférez arrêter le tour, cliquez sur le bouton carré **Interrupt** dans l’angle de la demande.

Lorsque la [mémoire partagée](/docs/workspace/shared-memory/) est activée, LeapMux autorise lui-même les commandes avec lesquelles un agent lit la mémoire et en modifie les entrées, comme `leapmux memory create`. Aucune demande n’apparaît pour une telle commande, à condition qu’elle soit exécutée seule, sans pipe, ni variable, ni option `--file`, ni seconde commande. Pour un agent sur une machine Windows, toutes les demandes apparaissent tout de même. Les règles de la mémoire déterminent toujours quelles modifications nécessitent votre accord.

À côté de ces boutons, de nombreuses demandes affichent un signe moins, **Smart** et **Bypass**. **Smart** et **Bypass** changent le mode de la session en même temps que votre approbation. Le signe moins (**Unchanged**) conserve le mode.

Si un agent n’offre aucun moyen de refuser une action, LeapMux affiche **Cancel**. Ce bouton refuse l’action et met fin au tour.

### Répondre depuis la barre latérale {#answer-from-the-sidebar}

La [liste sous **Workspaces**](/docs/workspace/attention/) affiche les demandes de tous vos agents, chacune avec sa commande ou son fichier. Vous n’avez pas besoin d’ouvrir l’onglet.

- **Allow** autorise cette seule action. Ce bouton ne donne jamais d’approbation valable plus longtemps.
- La flèche à côté de **Allow** ouvre un menu avec **Allow and Use Smart Permissions** et **Allow and Use Bypass Permissions**. Ces deux commandes autorisent l’action, puis changent le mode de la session. Le menu n’affiche que les modes dont l’agent dispose et qu’il n’utilise pas encore.
- **Deny** refuse l’action. Lorsque le refus met aussi fin au tour, le bouton est **Cancel**.

Un bouton est désactivé lorsque la demande ne propose pas la réponse correspondante, ou lorsque vous devez lire toute la demande pour choisir. Cliquez alors sur l’élément et répondez dans la discussion.

## Répondre à une question {#answer-a-question}

{{< screenshot src="question-prompt-banner" alt="Une question d’un agent avec trois options, un champ contenant le texte Type a custom answer, et les boutons Stop, Use Recommended et Submit" caption="Sélectionnez une option, ou saisissez votre propre réponse." >}}

Sélectionnez une option ou saisissez une réponse dans le composer, puis cliquez sur **Submit**. Si une question n’accepte qu’une seule option, votre texte remplace l’option. Si elle accepte plusieurs options, l’agent reçoit votre texte en plus de celles-ci.

- **Use Recommended** répond à chaque question en attente par « Go with the recommended option. » (suivre l’option recommandée). Si une question n’accepte pas de texte, le bouton sélectionne les options que l’agent a marquées comme recommandées. S’il n’en a marqué aucune, le bouton est désactivé.
- **Stop** vous permet de refuser de répondre.

Certaines questions n’arrêtent pas l’agent. Une ligne au-dessus du composer indique alors que l’agent a posé une question. Cliquez sur **Answer** lorsque vous voulez y répondre. **Skip** ferme la question sans réponse.

## Approuver un plan {#approve-a-plan}

En mode Plan, l’agent rédige un plan et demande votre approbation avec **Plan ready for review**.

1. Lisez le plan dans la discussion.
2. Sélectionnez les autorisations à côté des boutons. Elles s’appliquent au travail qui suit votre approbation :
   - **Smart** est déjà sélectionné lorsque l’agent le propose. La session continue alors avec **Smart permissions**.
   - **Bypass** exécute tout sans demander votre accord.
   - Le signe moins (**Unchanged**) sélectionne le mode que l’agent utilise après un plan :
     - Claude Code revient au mode qui précédait le plan, même s’il s’agit de **Bypass permissions**. S’il a démarré en mode Plan, il revient à **Default**, qui vous demande votre accord.
     - Codex et GitHub Copilot conservent les autorisations qu’ils ont à ce moment-là, même s’il s’agit de **Bypass permissions**.
     - Qoder CLI utilise **Accept Edits**, qui modifie des fichiers sans demander votre accord.
   - Grok Build, DeepSeek Harness et Pi n’affichent pas ce choix. Ils continuent avec les autorisations qu’ils ont à ce moment-là.
3. Pour commencer le travail avec un contexte vide qui contient uniquement le plan, activez **Clear Context**. Le nombre à côté indique le taux de remplissage actuel du contexte.
4. Cliquez sur **Approve**. Pour modifier le plan, saisissez dans le composer ce qui ne convient pas, puis cliquez sur **Send Feedback**. **Reject** refuse le plan sans donner de raison. Dans ces deux derniers cas, l’agent reste en mode Plan.

OpenCode, Command Code et Hermes rédigent un plan et ne demandent pas d’approbation. Dans OpenCode et Command Code, changez vous-même de mode pour commencer le travail.

## Fournir un mot de passe ou une clé à un agent {#give-an-agent-a-password-or-a-key}

Certains agents peuvent demander un secret, comme le mot de passe `sudo` dont Hermes a besoin pour une commande. Le champ masque la valeur jusqu’à ce que vous cliquiez sur **Show Value**.

- Votre navigateur conserve la valeur uniquement jusqu’à ce que vous l’envoyiez ou que vous rechargiez la page.
- LeapMux envoie la valeur à l’agent une seule fois et ne la stocke pas. La discussion affiche **Secret sent**.
- LeapMux ne contrôle pas ce que l’agent fait de la valeur.

N’envoyez jamais un mot de passe dans un message ordinaire. La discussion conserve tous les messages.

OpenCode stocke les secrets que vous lui fournissez. Pour les voir et les supprimer, ouvrez le menu **+** et choisissez **Stored Secrets…**.

## Utiliser la ligne de commande {#use-the-command-line}

Démarrez un agent avec un préréglage, ou changez le préréglage d’un agent en cours d’exécution :

```sh
leapmux agent open --provider claude --permissions smart
leapmux agent set <agent> --permissions bypass
```

`--permissions` échoue lorsque l’agent ne dispose pas du préréglage. Dans ce cas, l’option `--prefer-permissions smart` de `leapmux agent open` démarre l’agent dans son mode normal. `leapmux agent providers` répertorie les préréglages de chaque agent.

Répondez à un agent depuis un terminal ou depuis un script :

```sh
leapmux agent requests
leapmux agent approve <agent>
leapmux agent deny <agent> --message "Run the unit tests only"
```

Pour autoriser une action et changer ensuite le mode de la session, ajoutez le préréglage :

```sh
leapmux agent approve <agent> --permissions smart
```

Un agent ne peut ni approuver ses propres demandes ni modifier ses propres autorisations. Un terminal ou un agent qu’il a ouvert ne peut pas non plus le faire à sa place. En revanche, un agent peut faire l’un et l’autre pour un autre agent, sauf pour celui qui l’a ouvert. Un agent peut aussi en ouvrir un autre avec des autorisations plus étendues que les siennes, et la page [Modèle de confiance](/docs/security/trust-model/#what-an-agent-can-reach) explique comment refuser cette ouverture. Pour les questions et pour les secrets, utilisez [`leapmux agent answer`](/docs/reference/commands/agents/#leapmux-agent-answer). Cette commande demande un secret au moyen d’une saisie masquée, et elle refuse un secret écrit dans la commande.

## En cas de problème {#if-something-goes-wrong}

- **LeapMux n’envoie pas votre approbation avec Clear Context :** LeapMux n’a pas pu lire le plan de l’agent, et un nouveau contexte ne contiendrait pas ce plan. Désactivez **Clear Context**, puis approuvez de nouveau le plan.
- **Smart permissions n’apparaît pas :** votre agent ne propose pas ce mode, ou votre compte ou son administrateur ne l’autorise pas.
- **L’agent ne continue pas, et vous ne voyez aucune demande :** il est possible qu’un autre agent ou un sous-agent attende votre réponse. La barre latérale répertorie les onglets qui ont besoin de vous. Consultez la page [Onglets qui ont besoin de vous](/docs/workspace/attention/).
- **macOS demande l’accès à un dossier :** cette question provient de macOS et non de l’agent. La page [Installer LeapMux](/docs/getting-started/installation/) explique comment y répondre une fois pour toutes.

## Pages associées {#related}

- [Discuter avec un agent](/docs/agents/chat/) : arrêtez un agent et modifiez ses autres paramètres.
- [Worktrees et branches](/docs/workspace/worktrees-and-branches/) : donnez à chaque agent sa propre copie des fichiers.
- [Matrice des fonctionnalités](/docs/reference/agent-feature-matrix/) : approbations, questions et mode Plan pour chaque agent.
