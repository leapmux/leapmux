---
title: "Obter uma segunda opinião"
description: "Peça a um agente de outra empresa que revise uma alteração antes do merge: no aplicativo, com a skill /leapmux-review ou em um script com resposta verificada."
type: docs
weight: 4
source_blob: 5a52a44534999d542fad4486db3787be3dd329cf
---

Um agente que revisa a própria alteração muitas vezes deixa passar o mesmo erro duas vezes. Este guia mostra como pedir a um segundo agente, com um modelo de outra empresa, que leia a alteração e relate o que está errado.

No exemplo, o Claude Code fez a alteração, e o Codex a revisa.

## Antes de começar {#before-you-begin}

- Uma alteração em um branch, com ou sem commit.
- Um segundo agente que funcione no LeapMux. Consulte [Agentes compatíveis](/agents/).

## No aplicativo {#in-the-app}

1. Selecione a aba do agente que fez a alteração. Assim, um novo agente é iniciado na mesma pasta.
2. Clique em **New Agent** na barra de abas. Mantenha **Use Current State**, para que o revisor veja os mesmos arquivos.
3. Selecione o Codex abaixo da caixa de mensagem.
4. Clique em **More Agent Options** (**…**). Na lista **Settings**, abra **Permissions** e selecione **Read Only**. O Codex passa a perguntar a você antes de alterar um arquivo. Para outro agente, mantenha um modo que pergunte a você.
5. Digite a tarefa e clique em **Send**:

   ```text
   Review the change on this branch against main, including the changes without a commit. Look for wrong conditions, missing error handling, and race conditions. Do not change any file. Report each problem with its file, its line, and an example that shows it.
   ```

6. Leia o relatório e verifique cada problema no código. Um revisor também pode estar errado.
7. Selecione no chat um item correto do relatório e clique em **Copy**. Cole-o no composer do primeiro agente e peça a correção.
8. Feche a aba do revisor. A pasta e a alteração são mantidas.

## Com a skill {#with-the-skill}

O próprio agente que fez a alteração pode iniciar o revisor. [Instale as Agent Skills](/docs/cli/agent-skills/) e envie esta mensagem na aba desse agente:

```text
/leapmux-review --provider codex Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

O revisor é aberto como uma aba filha. Seu agente o aguarda, compara cada problema relatado com o código e informa quais são reais.

Para rodar dois revisores de diferentes fornecedores de modelos em paralelo e combinar os resultados deles, passe `--reviewers 2` (ou repita `--provider`):

```text
/leapmux-review --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

Para usar uma [função](/docs/workspace/shared-memory/#give-an-agent-a-role) que define os seus revisores preferidos e as suas instruções, passe `--role <role>` (com `--reviewers <n>` para limitar quantos agentes prontos da função são abertos):

```text
/leapmux-review --role Reviewer --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

## Em um script {#from-a-script}

Um script precisa de uma resposta que ele possa ler. Com `--output-schema`, o LeapMux verifica a resposta com base em um JSON Schema. Quando a resposta não corresponde a ele, o LeapMux pede ao agente uma nova resposta, no máximo duas vezes.

Rode estes comandos em uma aba de terminal do LeapMux, na pasta da alteração. O LeapMux define `LEAPMUX_DIR` nessa aba e faz o Git ignorar a pasta `tmp` dentro desse diretório. Primeiro, escreva o esquema:

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/review-schema.json" <<'EOF'
{
  "type": "object",
  "required": ["verdict", "findings"],
  "properties": {
    "verdict": { "type": "string", "enum": ["approve", "changes_requested"] },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["severity", "file", "line", "problem"],
        "properties": {
          "severity": { "type": "string", "enum": ["high", "medium", "low"] },
          "file": { "type": "string" },
          "line": { "type": "integer" },
          "problem": { "type": "string" }
        }
      }
    }
  }
}
EOF
```

Depois, inicie o revisor e aguarde a resposta dele:

```sh
leapmux agent open --provider codex --title change-review --no-focus \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json" \
  --message "Review the change on this branch against main, including the changes without a commit. Do not change any file."
```

O comando exibe a resposta em JSON e termina com `0`. Sem `--provider`, `--model`, `--effort` ou `--permissions`, `leapmux agent open` usa os seus [padrões de inicialização](/docs/agents/permissions/#launch-defaults). O comando termina com `6` quando o tempo se esgota, quando o revisor aguarda a sua aprovação ou quando nenhuma resposta correspondeu ao esquema. Nesse caso, veja do que o revisor precisa:

```sh
leapmux agent requests title:change-review
leapmux agent messages title:change-review --limit 5
```

Responda ao revisor ou dê mais tempo a ele. Depois, peça a resposta novamente, porque o LeapMux verifica uma resposta apenas enquanto um comando a aguarda:

```sh
leapmux agent send title:change-review "Report the result now." \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"
```

No final, feche o revisor. A opção `--worktree keep` garante que a pasta e o branch sejam mantidos:

```sh
leapmux agent close title:change-review --worktree keep
```

O comando `leapmux skill show leapmux-review --reference review-schemas` exibe mais esquemas, por exemplo, para a revisão de um plano.

## Próximos passos {#next-steps}

- [Revisar uma alteração e enviar comentários](/docs/guides/review-a-change/): envie os seus próprios comentários sobre linhas específicas.
- [Rodar agentes a partir da CI](/docs/guides/run-in-ci/): rode um agente a partir de um job de CI.
- [Agent Skills](/docs/cli/agent-skills/): consulte vários agentes sobre uma decisão difícil com `/leapmux-council`.
