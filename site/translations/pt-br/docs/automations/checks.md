---
title: "Verificações e condições"
description: "Escreva comandos de verificação e condições Only if para automações: códigos de saída, shells, formatação YAML, limites de saída e exemplos testados."
type: docs
weight: 2
source_blob: f202c11261e7d630c5836cd69a98e6ee756fa0bd
---

Uma **verificação** consulta um sistema em intervalos regulares e inicia uma execução quando encontra um problema. Uma condição **Only if** roda antes de cada execução programada ou disparada por verificação e decide se a execução pode começar. Esta página explica os códigos de saída, os shells, os limites e apresenta comandos testados.

## Códigos de saída lado a lado {#exit-codes-side-by-side}

As verificações e as condições **Only if** dão significados opostos ao código de saída `0`:

| Código de saída | Em uma verificação (`check`) | Em uma condição (`only_if`) |
| --- | --- | --- |
| `0` | Nada a fazer. Nenhuma execução começa. | A condição é verdadeira. A execução começa. |
| `1` | Problema encontrado. Uma execução começa. | A condição não é verdadeira. Nenhuma execução começa. |
| `2` a `125` | Problema encontrado. Uma execução começa. | Erro. Nenhuma execução começa, e o LeapMux avisa você sem pausar a automação. |
| `126` ou superior | Erro. Três erros seguidos avisam você enquanto a verificação mantém o intervalo. | Erro. Nenhuma execução começa, e o LeapMux avisa você sem pausar a automação. |

Em uma verificação, saia com `126` em vez de `1` diante de uma falha de transporte ou ausência de login. Com isso, o LeapMux pula a execução em vez de iniciar um agente a cada intervalo e mostra um alerta em **Tabs That Need You** após três erros seguidos. Em uma condição **Only if**, saia com `2` em caso de erro para que o LeapMux mostre um alerta imediatamente sem pausar a automação, em vez de confundir o erro com “nada a fazer”.

Enquanto uma execução iniciada por uma verificação está em execução, o LeapMux retém essa verificação em vez de rodá-la no intervalo dela e, depois que a execução termina, aguarda 30 minutos antes de verificar novamente. Consulte [Execuções sobrepostas](/docs/automations/runs/#overlapping-runs) para saber como as verificações interagem com outros eventos e pastas compartilhadas.

## Como o LeapMux roda os comandos {#how-leapmux-runs-commands}

O LeapMux roda cada verificação e condição diretamente no Worker, com a sua conta do sistema operacional e sem solicitação de aprovação.

- **Ambiente do shell:** O LeapMux carrega o ambiente do seu shell de login (incluindo `PATH` e variáveis exportadas) e depois roda o comando em um shell limpo sem carregar perfis interativos. Aliases e funções de `~/.bashrc` ou `~/.zshrc` não existem em uma verificação; por isso, use o nome do programa no `PATH` ou o caminho completo dele.
- **Programas ausentes:** `sh`, `bash`, `zsh`, `fish` e PowerShell saem com `127` quando um programa está ausente, o que o LeapMux trata como erro. `tcsh`, `csh`, `nu`, `xonsh` e `elvish` ocultam um programa ausente atrás do código de saída `1` ou `2`, o que parece um problema em uma verificação. Em **Only if**, `tcsh`, `csh`, `nu` e `xonsh` também ocultam um programa ausente ou um erro atrás do código de saída `1`, o que parece “sem execução”. Teste o comando antes com **Test Check**, **Test Condition** ou `leapmux automation test`.
- **Pipes:** Em um pipe (`a | b`), somente o último programa fornece o código de saída. Salve a saída de um programa em uma variável com `|| exit 126` (ou `|| exit 2` em **Only if**) em vez de enviá-la diretamente por pipe para outro comando.
- **Sintaxe de shell:** `&&` e `||` não funcionam no `nu`, no `elvish` nem no Windows PowerShell 5. No PowerShell, termine com `exit 1` quando nenhuma execução puder começar.
- **Frequência da condição:** Uma condição **Only if** roda antes de cada execução; por isso, para um evento de verificação, ela pode rodar a cada intervalo. **Run Now** não consulta a condição.

### Escrever comandos em YAML com `|` {#write-commands-in-yaml-with-}

Em um arquivo YAML de automação, escreva uma verificação ou uma condição depois de um bloco escalar literal (`check: |` ou `only_if: |`):

```yaml
events:
  - check: |
      df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
    every: 30m
```

Um bloco literal mantém aspas, dois-pontos, caracteres `#` e quebras de linha inalterados. Sem `|`, o YAML interpreta dois-pontos como mapeamentos e `#` como comentários, o que quebra comandos de shell silenciosamente ou faz o arquivo ser recusado.

### O que o agente recebe de uma verificação {#what-the-agent-receives-from-a-check}

Quando uma verificação inicia uma execução de agente, o LeapMux combina a saída padrão e a saída de erro padrão da verificação e as envia ao agente marcadas como dados. As execuções em terminal não recebem a saída da verificação.

- O LeapMux corta a saída em 4.096 bytes (4 KB) para que um comando muito verboso não encha o contexto.
- Exiba somente os fatos de que o agente precisa, como um código de status, um ponto de montagem ou uma URL de execução.
- **Nunca exiba texto de terceiros** (como descrições de issues, comentários de pull requests ou corpos de resposta HTTP não confiáveis) a partir de uma verificação. Marcar a saída da verificação como dados não impede que uma instrução oculta influencie um agente. Consulte [Modelo de confiança](/docs/security/trust-model/#content-that-you-did-not-write).

## Exemplos testados {#tested-examples}

Os comandos POSIX abaixo foram testados em `sh`, `bash` e `zsh -f`, e os comandos Fish foram testados em `fish`. Os exemplos em PowerShell são para o PowerShell 7 (`-SkipHttpErrorCheck` não existe no Windows PowerShell 5).

### Only if: pull requests abertos do Dependabot {#only-if-open-dependabot-pull-requests}

Sai com `0` quando há pelo menos um pull request aberto do Dependabot, `1` quando não há nenhum e `2` quando o `gh` falha, para que erros nunca fiquem ocultos:

```sh
# sh, bash e zsh. A primeira linha termina com 2, para que um erro do gh seja tratado como erro aqui.
prs=$(gh pr list --author app/dependabot --json number --jq '.[].number') || exit 2
[ -n "$prs" ]
```

```fish
set prs (gh pr list --author app/dependabot --json number --jq '.[].number'); or exit 2
test -n "$prs"
```

### Verificação: um endpoint web que precisa responder 200 {#check-a-web-endpoint-that-must-answer-200}

Diferencia um erro de transporte (`exit 126`) de uma resposta HTTP diferente de 200 (`exit 1`):

```sh
# sh, bash e zsh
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

### Verificação: uso de disco no Worker {#check-disk-usage-on-the-worker}

```sh
# sh, bash, zsh e fish
df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
```

```powershell
$full = Get-PSDrive -PSProvider FileSystem | Where-Object { $_.Used + $_.Free -gt 0 } |
  Where-Object { $_.Used / ($_.Used + $_.Free) -gt 0.9 }
if (-not $full) { exit 0 }
$full | ForEach-Object { '{0} is {1:P0} full' -f $_.Root, ($_.Used / ($_.Used + $_.Free)) }
exit 1
```

### Verificação: CI com falha em `main` {#check-failed-ci-on-main}

Usa o login normal do `gh` no Worker. Sai com `0` enquanto a CI ainda está em execução ou quando um pull request aberto desta automação (`automation/ci-*`) já aguarda revisão, e sai com `126` se o `gh` falhar:

```sh
# sh, bash e zsh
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

## Páginas relacionadas {#related}

- [Criar uma automação](/docs/automations/create-an-automation/): combine eventos, atrasos aleatórios e condições.
- [Execuções, limpeza e alterações feitas por agentes](/docs/automations/runs/): veja como funcionam as execuções sobrepostas e quando execuções seguidas com falha ou sem solução pausam uma automação ou um evento de verificação.
- [Modelo de confiança](/docs/security/trust-model/): limites de segurança dos comandos e da saída das verificações.
