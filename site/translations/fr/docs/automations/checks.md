---
title: "Vérifications et conditions"
description: "Écrivez des vérifications et conditions Only if pour vos automatisations : codes de sortie, shells, format YAML, limites de sortie et exemples testés."
type: docs
weight: 2
source_blob: f202c11261e7d630c5836cd69a98e6ee756fa0bd
---

Une **vérification** interroge un système à intervalle régulier et démarre une exécution lorsqu’elle détecte un problème. Une condition **Only if** s’exécute avant chaque exécution planifiée ou déclenchée par une vérification et décide si l’exécution peut démarrer. Cette page explique leurs codes de sortie, les shells utilisés, les limites et des commandes testées.

## Codes de sortie côte à côte {#exit-codes-side-by-side}

Les vérifications et les conditions **Only if** donnent au code de sortie `0` des sens opposés :

| Code de sortie | Dans une vérification (`check`) | Dans une condition (`only_if`) |
| --- | --- | --- |
| `0` | Rien à faire. Aucune exécution ne démarre. | Condition remplie. L’exécution démarre. |
| `1` | Problème détecté. Une exécution démarre. | Condition non remplie. Aucune exécution ne démarre. |
| `2` à `125` | Problème détecté. Une exécution démarre. | Erreur. Aucune exécution ne démarre, et LeapMux vous alerte sans mettre l’automatisation en pause. |
| `126` ou plus | Erreur. Trois erreurs de suite vous alertent pendant que la vérification conserve son intervalle. | Erreur. Aucune exécution ne démarre, et LeapMux vous alerte sans mettre l’automatisation en pause. |

Dans une vérification, terminez avec le code `126` plutôt que `1` en cas d’erreur de transport ou d’authentification manquante. LeapMux ignore alors l’exécution au lieu de démarrer un agent à chaque intervalle, et affiche une alerte dans **Tabs That Need You** après trois erreurs de suite. Dans une condition **Only if**, renvoyez `2` en cas d’erreur afin que LeapMux affiche une alerte immédiatement sans mettre l’automatisation en pause, au lieu de confondre l’erreur avec « rien à faire ».

Tant qu’une exécution déclenchée par une vérification travaille, LeapMux retient cette vérification au lieu de l’exécuter à son intervalle, puis attend 30 minutes après la fin de l’exécution avant de vérifier à nouveau. Consultez la section [Exécutions simultanées](/docs/automations/runs/#overlapping-runs) pour savoir comment les vérifications interagissent avec les autres événements et les dossiers partagés.

## Comment LeapMux exécute les commandes {#how-leapmux-runs-commands}

LeapMux exécute chaque vérification et chaque condition directement sur le Worker avec votre compte du système d’exploitation et sans demande d’approbation.

- **Environnement du shell :** LeapMux charge l’environnement de votre shell de connexion (y compris `PATH` et les variables exportées), puis exécute la commande dans un shell propre sans charger les profils interactifs. Les alias et les fonctions définis dans `~/.bashrc` ou `~/.zshrc` n’existent donc pas dans une vérification : utilisez le nom d’un programme présent dans `PATH` ou son chemin complet.
- **Programmes manquants :** `sh`, `bash`, `zsh`, `fish` et PowerShell renvoient `127` lorsqu’un programme est absent, ce que LeapMux traite comme une erreur. `tcsh`, `csh`, `nu`, `xonsh` et `elvish` masquent un programme manquant derrière le code de sortie `1` ou `2`, ce qui ressemble à un problème dans une vérification. Dans **Only if**, `tcsh`, `csh`, `nu` et `xonsh` masquent aussi un programme manquant ou une erreur derrière le code de sortie `1`, ce qui ressemble à « aucune exécution ». Testez d’abord la commande avec **Test Check**, **Test Condition** ou `leapmux automation test`.
- **Pipes :** dans un pipe (`a | b`), seul le dernier programme fournit le code de sortie. Enregistrez la sortie d’un programme dans une variable avec `|| exit 126` (ou `|| exit 2` dans **Only if**) au lieu de la rediriger directement vers une autre commande.
- **Syntaxe du shell :** `&&` et `||` ne fonctionnent ni dans `nu`, ni dans `elvish`, ni dans Windows PowerShell 5. Dans PowerShell, terminez par `exit 1` lorsqu’aucune exécution ne doit démarrer.
- **Fréquence d’évaluation des conditions :** une condition **Only if** s’exécute avant chaque exécution ; pour un événement de vérification, elle peut donc s’exécuter à chaque intervalle. **Run Now** n’évalue pas la condition.

### Écrire les commandes en YAML avec `|` {#write-commands-in-yaml-with-}

Dans le fichier YAML d’une automatisation, placez une vérification ou une condition après un bloc littéral (`check: |` ou `only_if: |`) :

```yaml
events:
  - check: |
      df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
    every: 30m
```

Un bloc littéral conserve les guillemets, les deux-points, les caractères `#` et les sauts de ligne tels quels. Sans `|`, YAML interprète les deux-points comme des associations clé-valeur et `#` comme des commentaires, ce qui fausse silencieusement les commandes shell ou fait rejeter le fichier.

### Ce que l’agent reçoit d’une vérification {#what-the-agent-receives-from-a-check}

Lorsqu’une vérification déclenche une exécution avec un agent, LeapMux combine la sortie standard et la sortie d’erreur de la vérification. LeapMux les transmet à l’agent en les marquant comme données. Lors d’une exécution dans un terminal, le shell ne reçoit aucune sortie de la vérification.

- LeapMux tronque la sortie à 4 096 octets (4 Ko) afin qu’une commande bavarde ne remplisse pas le contexte.
- Affichez uniquement les faits dont l’agent a besoin, comme un code d’état, un point de montage ou l’URL d’une exécution.
- **N’affichez jamais de texte écrit par des inconnus** (comme le corps d’un ticket, des commentaires de pull request ou des corps de réponse HTTP non fiables) dans une vérification. Marquer la sortie d’une vérification comme données n’empêche pas une instruction dissimulée d’influencer un agent. Consultez la section [Modèle de confiance](/docs/security/trust-model/#content-that-you-did-not-write).

## Exemples testés {#tested-examples}

Les commandes POSIX ci-dessous ont été testées dans `sh`, `bash` et `zsh -f`, et les commandes Fish dans `fish`. Les exemples PowerShell ciblent PowerShell 7 (`-SkipHttpErrorCheck` n’existe pas dans Windows PowerShell 5).

### Only if : pull requests Dependabot ouvertes {#only-if-open-dependabot-pull-requests}

Renvoie `0` lorsqu’au moins une pull request Dependabot est ouverte, `1` lorsqu’aucune n’est ouverte, et `2` si `gh` échoue afin qu’aucune erreur ne soit masquée :

```sh
# sh, bash et zsh. La première ligne s’arrête avec 2 afin qu’une erreur de gh reste une erreur ici.
prs=$(gh pr list --author app/dependabot --json number --jq '.[].number') || exit 2
[ -n "$prs" ]
```

```fish
set prs (gh pr list --author app/dependabot --json number --jq '.[].number'); or exit 2
test -n "$prs"
```

### Vérification : un point de terminaison web qui doit répondre 200 {#check-a-web-endpoint-that-must-answer-200}

Distingue une erreur de transport (`exit 126`) d’une réponse HTTP autre que 200 (`exit 1`) :

```sh
# sh, bash et zsh
code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://shop.example.com/health) || exit 126
[ "$code" = 200 ] && exit 0
echo "https://shop.example.com/health answers with HTTP $code"
exit 1
```

```fish
set code (curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://shop.example.com/health); or exit 126
test "$code" = 200; and exit 0
echo "https://shop.example.com/health answers with HTTP $code"
exit 1
```

```powershell
# PowerShell 7
try { $code = (Invoke-WebRequest https://shop.example.com/health -TimeoutSec 20 -SkipHttpErrorCheck).StatusCode } catch { exit 126 }
if ($code -eq 200) { exit 0 }
"https://shop.example.com/health answers with HTTP $code"
exit 1
```

### Vérification : utilisation du disque sur le Worker {#check-disk-usage-on-the-worker}

```sh
# sh, bash, zsh et fish
df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
```

```powershell
$full = Get-PSDrive -PSProvider FileSystem | Where-Object { $_.Used + $_.Free -gt 0 } |
  Where-Object { $_.Used / ($_.Used + $_.Free) -gt 0.9 }
if (-not $full) { exit 0 }
$full | ForEach-Object { '{0} is {1:P0} full' -f $_.Root, ($_.Used / ($_.Used + $_.Free)) }
exit 1
```

### Vérification : échec de la CI sur `main` {#check-failed-ci-on-main}

Utilise l’authentification habituelle de `gh` sur le Worker. Renvoie `0` tant que la CI est en cours ou lorsqu’une pull request ouverte créée par cette automatisation (`automation/ci-*`) attend déjà une relecture, et renvoie `126` si `gh` échoue :

```sh
# sh, bash et zsh
run=$(gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"') || exit 126
open=$(gh pr list --state open --limit 100 --json headRefName,url \
  --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""') || exit 126
case $run in
  failure*|timed_out*|startup_failure*) ;;
  *) exit 0 ;;
esac
[ -z "$open" ] || exit 0
echo "CI failed on main: ${run#* }"
exit 1
```

```fish
set run (gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"'); or exit 126
set open (gh pr list --state open --limit 100 --json headRefName,url \
  --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""'); or exit 126
string match -qr '^(failure|timed_out|startup_failure) ' -- "$run"; or exit 0
test -z "$open"; or exit 0
echo "CI failed on main: "(string split -f 2 ' ' -- "$run")
exit 1
```

```powershell
$run = gh run list --branch main --workflow CI --event push --limit 1 --json conclusion,url | ConvertFrom-Json
if ($LASTEXITCODE -ne 0) { exit 126 }
$open = gh pr list --state open --limit 100 --json headRefName,url | ConvertFrom-Json |
  Where-Object headRefName -like 'automation/ci-*'
if ($LASTEXITCODE -ne 0) { exit 126 }
if ($run.conclusion -notin 'failure', 'timed_out', 'startup_failure') { exit 0 }
if ($open) { exit 0 }
"CI failed on main: $($run.url)"
exit 1
```

## Pages associées {#related}

- [Créer une automatisation](/docs/automations/create-an-automation/) : combinez événements, délais aléatoires et conditions.
- [Exécutions, nettoyage et modifications par les agents](/docs/automations/runs/) : voyez comment fonctionnent les exécutions simultanées et quand des exécutions consécutives en échec ou non résolues mettent en pause une automatisation ou un événement de vérification.
- [Modèle de confiance](/docs/security/trust-model/) : limites de sécurité des commandes de vérification et de leur sortie.
