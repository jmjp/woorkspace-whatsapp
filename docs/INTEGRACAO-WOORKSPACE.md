# Integração com o woorkspace

Este documento explica como transformar o `woorkspace-whatsapp` em uma **integração do módulo de
Integrações do woorkspace**, configurar o segredo, testar as operações, usar em automações e
receber eventos por webhook.

Pré-requisitos:

- gateway implantado e acessível por **HTTPS** (veja [DEPLOY.md](DEPLOY.md));
- **API key** do gateway (`GATEWAY_API_KEYS`);
- número de WhatsApp **pareado** (`GET /api/v1/status` → `state: "connected"`);
- acesso ao woorkspace com permissão para criar/editar integrações e automações.

---

## O que é importado

O gateway entrega dois artefatos compatíveis com o módulo de Integrações:

| Artefato | Local | Conteúdo |
| --- | --- | --- |
| OpenAPI 3.0.3 | `https://<domínio>/openapi.yaml` (fonte: [`internal/api/openapi.yaml`](../internal/api/openapi.yaml)) | 11 operações, `security: ApiKeyAuth` no header `X-API-Key`, `servers[0].url` com a URL pública |
| Manifesto `integration/v1` | [`integrations/woorkspace-integration.json`](../integrations/woorkspace-integration.json) | 11 operações já compiladas, `auth.type: api_key`, segredo `WHATSAPP_API_KEY`, `base_url` |

Os dois foram gerados/validados pelo **próprio importador/lint do módulo de Integrações** do
woorkspace. Não invente um formato diferente: o manifesto é o contrato que o runner usa para
validar entrada/saída e o OpenAPI é a origem oficial. O comando `make integration-verify` roda
esse lint contra o repositório do woorkspace (veja
[Regenerar e validar o manifesto](#regenerar-e-validar-o-manifesto)).

### As 11 operações

| ID | Método e rota | Entrada | Retorno principal |
| --- | --- | --- | --- |
| `check_number` | `GET /api/v1/contacts/check` | `phone` (query) | `results[]` (`phone`, `jid`, `exists`, `verified_name`) |
| `list_inbox` | `GET /api/v1/inbox` | `since?`, `limit?` | `messages[]`, `count`, `next_since` |
| `send_bulk` | `POST /api/v1/messages/bulk` | `messages[]` (`to`, `text`), `interval_ms?` | `sent`, `failed`, `results[]` |
| `send_link` | `POST /api/v1/messages/link` | `to`, `url`, `title?`, `description?`, `text?` | `id`, `to`, `chat_jid`, `status`, `timestamp` |
| `send_media` | `POST /api/v1/messages/media` | `to`, `type?` (default `document`), `url`, `artifact_url`, `base64`, `content`, `mimetype?`, `filename?`, `caption?` | `id`, `to`, `chat_jid`, `type`, `status`, `timestamp` |
| `send_text` | `POST /api/v1/messages/text` | `to`, `text` | `id`, `to`, `chat_jid`, `phone`, `status`, `timestamp` |
| `z_get_message` | `GET /api/v1/messages/{id}` | `id` (path) | `message`, `receipts[]` |
| `z_get_pairing` | `GET /api/v1/pairing` | — | `state`, `logged_in`, `phone`, `qr` |
| `z_start_pairing` | `POST /api/v1/pairing/start` | — | `state` (HTTP `202`) |
| `z_get_status` | `GET /api/v1/status` | — | `gateway`, `whatsapp`, `counters` |
| `z_test_webhook` | `POST /api/v1/webhooks/test` | — | `enqueued` (HTTP `202`) |

### Por que os IDs `z_*` (limite de 6 do brief)

O Copilot do woorkspace recebe no **brief** no máximo **6 operações por integração**, ordenadas por
`op_id`, e **não avisa quando trunca** (`briefOperationLimit` em
`internal/modules/assistant/tools/brief.go` do woorkspace-backend). Com 11 operações, o
`send_media` ficava de fora e o Copilot concluía que a integração “só envia texto”.

Por isso as 5 operações **administrativas** ganharam o prefixo `z_` (labels iguais): elas ordenam
depois das 6 de automação. A ordem que o brief vê é exatamente:

```text
check_number, list_inbox, send_bulk, send_link, send_media, send_text,
z_get_message, z_get_pairing, z_start_pairing, z_get_status, z_test_webhook
```

As **rotas HTTP não mudaram**; mudaram apenas os `operationId` do OpenAPI e os IDs da integração.
As 6 primeiras são o conjunto útil para automação — inclusive envio de arquivo (`send_media`).
Ao atualizar o contrato, inicie uma **nova conversa** com o Copilot para ele montar o brief novo.

O manifesto define `timeout_ms` e `rate_limit_per_min` por operação (o runner do woorkspace
aplica esses limites; eles são independentes do rate limit global do gateway):

| Operação | `timeout_ms` | `rate_limit_per_min` |
| --- | --- | --- |
| `check_number` | 10000 | 60 |
| `list_inbox` | 10000 | 120 |
| `send_bulk` | 15000 | 6 |
| `send_link` | 10000 | 60 |
| `send_media` | 15000 | 20 |
| `send_text` | 10000 | 60 |
| `z_get_message` | 8000 | 120 |
| `z_get_pairing` | 8000 | 10 |
| `z_start_pairing` | 8000 | 3 |
| `z_get_status` | 8000 | 30 |
| `z_test_webhook` | 8000 | 5 |

As rotas de **pareamento por código** (`/api/v1/pairing/phone`) e **logout**
(`/api/v1/pairing/logout`) **não** estão no OpenAPI/manifesto de propósito: são ações
operacionais feitas em `/ui` ou por curl, não ações de automação.

`base_url` do manifesto e `servers[0].url` do OpenAPI apontam para
`https://whatsapp.13.140.236.19.sslip.io`. Se o domínio mudar, atualize os dois e **sincronize o
OpenAPI** na integração (veja [DEPLOY › Mudança de domínio](DEPLOY.md#mudança-de-domínio)).

---

## Importar no woorkspace

Há dois caminhos; ambos criam a mesma integração.

### Opção A — importar pelo OpenAPI (URL)

1. No woorkspace, abra **Integrações**.
2. Escolha **Importar OpenAPI**.
3. Informe a URL pública:

   ```text
   https://whatsapp.13.140.236.19.sslip.io/openapi.yaml
   ```

4. Dê um nome (ex.: `WhatsApp`) e confirme a importação.
5. Confira o `base_url` resultante (padrão: `servers[0].url` do documento). Se o woorkspace
   oferecer campo de **URL base** na importação, ele pode ser usado para sobrescrever o domínio
   sem recompilar o gateway.
6. Importações por URL passam a gravar `source_url` na integração — é o que permite o botão
   **Atualizar contrato** funcionar em 1 clique depois.

> O servidor do woorkspace precisa conseguir **baixar** essa URL. Se o gateway estiver protegido
> por firewall/allowlist, libere a saída do woorkspace ou importe o arquivo/JSON (opção B).

### Opção B — colar o manifesto JSON

1. Abra [`integrations/woorkspace-integration.json`](../integrations/woorkspace-integration.json)
   e copie o conteúdo completo.
2. Em **Integrações**, use **Importar manifesto**/ **Criar integração** (a interface aceita o
   manifesto `integration/v1`).
3. Cole o JSON e confirme. O `base_url` vem do próprio arquivo.

O manifesto tem esta identidade:

```json
{
  "abi": "integration/v1",
  "slug": "woorkspace-whatsapp-whatsmeow",
  "name": "woorkspace WhatsApp (whatsmeow)",
  "version": "1.0.0",
  "base_url": "https://whatsapp.13.140.236.19.sslip.io",
  "auth": { "type": "api_key", "header": "X-API-Key",
            "secrets": [{ "name": "WHATSAPP_API_KEY", "required": true }] }
}
```

### Atualizar o contrato da integração existente

O botão/modal chama-se **“Atualizar contrato”** e adapta o fluxo conforme a origem da integração.
Não é preciso criar outra integração nem mudar o `integration_id` usado nas automações.

#### Integração com `source_url` (importada por URL)

1. Abra **Integrações → WhatsApp**. Na tela de detalhe da integração, clique em **“Atualizar
   contrato”**.
2. Aparece a confirmação: **“Atualizar as operações com o OpenAPI de `<source_url>`? Segredos e
   políticas por operação são preservados.”**
3. Confirme. A atualização é **1 clique**, sem pedir URL novamente.

Por baixo, o frontend chama `POST /api/v1/workspaces/{workspaceID}/integrations/{integrationID}/sync-openapi`
com body `{}`. O merge seguro mantém o **mesmo id**, **slug/nome**, **auth e nomes dos segredos**
(`WHATSAPP_API_KEY` continua válido), **variáveis** e as **políticas por operação**
(`timeout_ms`/`rate_limit_per_min`); atualiza `operations`, `base_url`, `version` e `description`.
Operações que sumiram do OpenAPI são removidas; operações novas entram. A URL usada fica em
`source_url` (no DTO de detalhe da integração).

#### Integração sem `source_url` (criada a partir de JSON/manifesto)

O modal abre um **seletor de arquivo** (`.json`, `.yaml`, `.yml`) e detecta o conteúdo:

- **OpenAPI** (JSON com `openapi`/`swagger`, ou YAML com `openapi:`) → o frontend envia
  `POST .../sync-openapi` com `{ "document": "<texto>" }`. O mesmo merge seguro é aplicado
  (mantém id, slug/nome, auth/segredos, variáveis e `timeout_ms`/`rate_limit_per_min`) e
  **YAML é suportado/convertido**.
- **Manifesto `integration/v1` em JSON** (objeto com array `operations`) → o frontend chama
  `PUT /api/v1/workspaces/{workspaceID}/integrations/{integrationID}` com o **manifesto completo**.
  É uma substituição **in-place**: mantém o mesmo id e os segredos declarados.
- **JSON inválido ou sem `operations`** → erro no modal, **sem chamada à API**.

O modal exibe o hint: **“Integrações importadas por URL sincronizam sozinhas; as criadas com
JSON/manifesto pedem o arquivo novo.”**

Depois de atualizar, inicie uma **nova conversa** com o Copilot (o brief é montado por turno) e
confira os inputs da operação.

#### Alternativa: pedir ao Copilot

A tool **`integration.sync_openapi`** continua disponível para OpenAPI:

- `integration_id` — obrigatório;
- `url` — opcional (OpenAPI https);
- `base_url` — opcional;
- `document` — opcional (documento inline).

Exemplo de frase: **“sincronize a integração WhatsApp do OpenAPI”**. Sem `url`, ele usa o
`source_url` salvo. Para substituir um manifesto `integration/v1` completo, use o fluxo de
arquivo/`PUT` acima.

#### Endpoints (referência)

```http
POST /api/v1/workspaces/{workspaceID}/integrations/{integrationID}/sync-openapi
Content-Type: application/json

{}
```

Ou, para OpenAPI sem `source_url`, envie o documento inline:

```json
{ "document": "openapi: 3.0.3\ninfo: ..." }
```

Para manifesto `integration/v1`, o corpo do `PUT` é o manifesto completo:

```http
PUT /api/v1/workspaces/{workspaceID}/integrations/{integrationID}
Content-Type: application/json

{ "abi": "integration/v1", "operations": [ ... ], ... }
```

A resposta do `sync-openapi` é `{ "data": { "integration": {...}, "warnings": [...] } }`; erros
seguem `application/problem+json`. `base_url` também é aceito como opcional no merge.

> Reimportar o manifesto manualmente ou criar uma integração nova **continua possível**, mas não é
> necessário: a atualização preserva a integração existente e o `integration_id`. Se preferir o
> caminho manual, use o JSON atualizado de
> [`integrations/woorkspace-integration.json`](../integrations/woorkspace-integration.json).

### Conferir as operações

Depois de importar:

- a lista deve ter **11 operações**, na ordem `check_number`, `list_inbox`, `send_bulk`,
  `send_link`, `send_media`, `send_text`, `z_get_message`, `z_get_pairing`, `z_start_pairing`,
  `z_get_status`, `z_test_webhook`;
- cada operação deve exibir os campos de entrada e o schema de saída (envelope `{ "data": ... }`);
- `send_media` deve listar também `artifact_url` (alias de `url`, usado por `deliver_artifact`) e
  `content` (texto/HTML inline, até 2 MiB), com `type` opcional (default `document`);
- nenhuma operação deve estar marcada como “não suportada”/com aviso de conversão;
- o Copilot/brief lista no máximo 6: as 6 primeiras da ordem acima; para ver todas, use
  `integration.list` ou o editor de automação.

Se alguma operação faltar, o contrato salvo está fora de sincronia: use **Atualizar contrato**
(ou peça ao Copilot); se o problema for no documento gerado pelo gateway, rode
`make integration-verify` e atualize de novo.

---

## Configurar o segredo

A autenticação da integração é `api_key` no header **`X-API-Key`**, com o segredo chamado
**`WHATSAPP_API_KEY`**.

1. Em **Integrações → WhatsApp → Segredos** (ou *Secrets*), crie o segredo:
   - **Nome**: `WHATSAPP_API_KEY` (exatamente assim; o manifesto referencia esse nome);
   - **Valor**: uma das chaves de `GATEWAY_API_KEYS` do gateway;
   - **Obrigatório**: sim.
2. Salve. O valor não deve aparecer em logs/telas depois de salvo.
3. Faça uma chamada de teste (`z_get_status`); se retornar `401 UNAUTHORIZED`, o segredo está
   ausente, com nome errado ou com valor diferente do gateway.

Para **rotacionar** a chave sem quebrar a automação:

1. No gateway, configure `GATEWAY_API_KEYS=<nova>,<antiga>` e faça deploy.
2. Atualize o segredo `WHATSAPP_API_KEY` no woorkspace para a nova chave.
3. Valide uma operação.
4. Remova a chave antiga do gateway e faça deploy de novo.

Detalhes operacionais: [OPERAÇÃO › Rotação de segredos](OPERACAO.md#6-rotação-de-segredos).

---

## Testar uma operação

No woorkspace, cada operação tem um botão de **teste** que usa o segredo configurado e valida a
resposta contra o schema `output`.

### 1. `z_get_status` (sem entrada)

Resposta esperada (exemplo):

```json
{
  "data": {
    "gateway": {
      "version": "dev",
      "uptime_seconds": 120,
      "webhook_enabled": false,
      "api_rate_per_min": 240,
      "max_media_bytes": 16777216
    },
    "whatsapp": {
      "state": "connected",
      "connected": true,
      "logged_in": true,
      "phone": "5511999998888",
      "push_name": "Woo",
      "updated_at": "2026-11-29T12:00:00Z"
    },
    "counters": { "inbound": 3, "outbound": 7, "webhooks_pending": 0 }
  }
}
```

Se `state` não for `connected`, o teste “passa” mas envios vão falhar: conclua o pareamento em
`/ui` (veja [README › Como parear](../README.md#como-parear)).

### 2. `check_number`

Entrada:

```json
{ "phone": "5511999998888" }
```

Saída:

```json
{ "data": { "results": [ { "phone": "5511999998888", "jid": "5511999998888@s.whatsapp.net", "exists": true } ] } }
```

### 3. `send_text` para o seu próprio número

Entrada:

```json
{ "to": "5511999998888", "text": "Teste de integração do woorkspace" }
```

Saída:

```json
{ "data": { "id": "3EB0...", "to": "5511999998888@s.whatsapp.net", "chat_jid": "5511999998888@s.whatsapp.net", "phone": "5511999998888", "type": "text", "status": "sent", "timestamp": "2026-11-29T12:00:01Z" } }
```

O `id` retornado pode ser consultado depois com `z_get_message` (status e recibos).

### Como o runner trata erros

O runner de integrações classifica a resposta HTTP:

| Resposta | Classificação | Efeito |
| --- | --- | --- |
| `2xx` | sucesso | valida `output`; se não casar, falha de contrato |
| `400/401/403/404/409/413/422` | **terminal** | não retenta; corrija entrada/segredo/estado |
| `408/425/429/5xx` | **retentável** | pode retentar (o gateway devolve `Retry-After` em 429/503) |

Isso significa:

- `WHATSAPP_NOT_PAIRED` (409) e `VALIDATION` (400/422) precisam de ação humana/correção;
- `WHATSAPP_NOT_CONNECTED` (503) e `RATE_LIMITED` (429) podem se resolver sozinhos;
- **atenção a duplicidade:** um `send_text` que o WhatsApp aceitou mas cuja resposta foi perdida
  pode ser retentado pelo runner. Deduplicate pelo `id`/conteúdo no consumidor quando possível.

---

## Usar em automação

Na automação do woorkspace, adicione a ação **“operação de integração”**, escolha a integração
`WhatsApp` e a operação. Os campos do schema `input` viram entradas mapeáveis a partir do
contexto da automação (cliente, cobrança, datas etc.).

Os exemplos abaixo são os **corpos JSON** que a operação recebe; no editor de automação, mapeie
cada campo para a variável correspondente do seu fluxo.

### Lembrete de vencimento (`send_text`)

```json
{
  "to": "5511999998888",
  "text": "Olá! Seu pagamento vence amanhã. Se já pagou, desconsidere esta mensagem."
}
```

Recomendações:

- Normalize o telefone para dígitos com DDI (`5511999998888`). Máscaras e números brasileiros sem
  DDI também são aceitos pelo gateway, mas o formato canônico evita surpresa.
- Faça **opt-in**: envie apenas para quem espera o contato. Isso reduz risco de denúncia/ban.
- Antes de campanhas, use `check_number` para descartar números sem WhatsApp.

### Cobrança com link (`send_link`)

```json
{
  "to": "5511999998888",
  "url": "https://app.woorkspace.com.br/pagamento/123",
  "title": "Pagamento woorkspace",
  "description": "Boleto/checkout da fatura 123",
  "text": "Olá! Segue o link para pagamento da sua fatura: https://app.woorkspace.com.br/pagamento/123"
}
```

O WhatsApp renderiza a prévia do link no aparelho do destinatário. `title`/`description` são
metadados opcionais; quando `text` é omitido, a própria URL é enviada como texto.

### Enviar arquivo e artefato

`send_media` aceita **`url`** (URL pública do arquivo), **`artifact_url`** (campo que a ação
`deliver_artifact` do woorkspace injeta por padrão; URL pré-assinada do artefato, validade de
**30 min**), **`base64`** ou **`content`** (texto/HTML inline). `artifact_url` é um **alias de
`url`**; use um dos dois, não os dois.

Inputs: `to` (**único obrigatório**), `type?` (default **`document`**), `url`, `artifact_url`,
`base64`, `content`, `mimetype?`, `filename?`, `caption?`. `content` tem limite de **2 MiB**
(acima disso: `413 PAYLOAD_TOO_LARGE`); para arquivos maiores ou binários, use `url`.

#### A) Arquivo por URL (PDF, planilha, imagem)

Na automação, use a ação **`call_operation`** apontando para a integração WhatsApp:

```json
{
  "action": "call_operation",
  "integration_id": "<id da integração WhatsApp>",
  "operation": "send_media",
  "input": {
    "to": "{{contato.telefone}}",
    "type": "document",
    "url": "https://storage.woorkspace.com.br/boletos/123.pdf",
    "filename": "boleto-123.pdf",
    "mimetype": "application/pdf",
    "caption": "Segue o boleto da fatura 123."
  }
}
```

Chamada direta equivalente no gateway (útil para testar antes de montar a automação):

```bash
curl -s -H "X-API-Key: $KEY" -H 'Content-Type: application/json' \
  -d '{
    "to":"5511999998888",
    "type":"document",
    "url":"https://storage.woorkspace.com.br/boletos/123.pdf",
    "filename":"boleto-123.pdf",
    "mimetype":"application/pdf",
    "caption":"Segue o boleto da fatura 123."
  }' \
  "$BASE/api/v1/messages/media" | jq
```

Regras: a URL precisa ser **https pública** (sem IP interno), o arquivo até **16 MiB**, e o
download/upload tem até 45 s no gateway — porém a operação `send_media` do runner tem
`timeout_ms: 15000` (15 s). Na prática, mídia grande/lenta pode estourar o timeout do runner:
prefira `send_link` para arquivos grandes ou reduza a mídia.

#### B) Artefato gerado no woorkspace (relatório)

1. Gere o artefato com a ação **`render_artifact`**:

   ```json
   {
     "action": "render_artifact",
     "template_id": "<template do relatório>",
     "input": { "cliente_id": "{{cliente.id}}" },
     "title": "Relatório do cliente",
     "filename": "relatorio.pdf",
     "share": true
   }
   ```

2. Entregue de uma das duas formas:

   **B1 — `deliver_artifact` com `send_media`** (o gateway recebe `artifact_url`):

   ```json
   {
     "action": "deliver_artifact",
     "artifact_id": "{{<node_id>.artifact_id}}",
     "integration_id": "<id da integração WhatsApp>",
     "operation": "send_media",
     "format": "pdf",
     "input": {
       "to": "{{contato.telefone}}",
       "type": "document",
       "filename": "relatorio.pdf",
       "caption": "Segue o relatório."
     },
     "url_field": "artifact_url"
   }
   ```

   `url_field` é opcional; o padrão é **`artifact_url`**.

   **B2 — `call_operation` com `send_link`** (recomendado para relatório):

   ```json
   {
     "action": "call_operation",
     "integration_id": "<id da integração WhatsApp>",
     "operation": "send_link",
     "input": {
       "to": "{{contato.telefone}}",
       "url": "{{<node_id>.public_url}}",
       "text": "Segue o link do relatório."
     }
   }
   ```

   O `public_url` é o link público do artefato; enviar o link evita o limite de 15 s e a expiração
   curta da URL pré-assinada.

> **Aviso honesto sobre `deliver_artifact`:** o arquivo entregue é a versão do artefato (HTML) com
> URL pré-assinada de **30 min**. Para entregar **PDF**, é preciso exportar o artefato — recurso
> ainda **não ligado à entrega** — ou enviar o link público (`send_link`). Não prometa PDF via
> `deliver_artifact` sem esse ajuste.

#### C) Conteúdo gerado pela IA como documento (inline)

Use `content` para enviar texto/HTML que a própria automação gerou, sem hospedar arquivo. O gateway
converte o conteúdo em arquivo e envia como documento; `type` pode ser omitido (default
`document`), e `filename`/`mimetype`/`caption` são os informados.

```json
{
  "action": "call_operation",
  "integration_id": "<id da integração WhatsApp>",
  "operation": "send_media",
  "input": {
    "to": "{{contato.telefone}}",
    "content": "{{<node>.text}}",
    "filename": "resumo-diario.html",
    "mimetype": "text/html",
    "caption": "Resumo diário gerado pela IA."
  }
}
```

Chamada direta equivalente:

```bash
curl -s -H "X-API-Key: $KEY" -H 'Content-Type: application/json' \
  -d '{
    "to":"5511999998888",
    "content":"<h1>Resumo diário</h1><p>...</p>",
    "filename":"resumo-diario.html",
    "mimetype":"text/html",
    "caption":"Resumo diário gerado pela IA."
  }' \
  "$BASE/api/v1/messages/media" | jq
```

- `to` continua **obrigatório**;
- `content` é alternativa a `url`/`artifact_url`/`base64` (não envie mais de uma fonte);
- limite de **2 MiB**; acima disso o gateway responde `413 PAYLOAD_TOO_LARGE` — para arquivos
  maiores ou binários, use `url` (arquivo hospedado/publicado).

### Lote de lembretes (`send_bulk`)

```json
{
  "interval_ms": 300,
  "messages": [
    { "to": "5511999998888", "text": "Lembrete: fatura 123 vence amanhã." },
    { "to": "5511888887777", "text": "Lembrete: fatura 456 vence amanhã." }
  ]
}
```

- Máximo de **50 mensagens** por lote (`GATEWAY_MAX_BULK_ITEMS`);
- `interval_ms` padrão **300**, mínimo **50** (o manifesto declara máximo 5000);
- uma falha **não** interrompe o lote: a resposta traz `sent`, `failed` e `results[]` com
  `ok`/`id`/`error`/`code` por destinatário — trate os itens com `ok: false` na automação;
- para volumes maiores, divida em vários lotes e mantenha intervalo; não use lote para spam.

### Ler respostas do cliente (`list_inbox`)

Alternativa ao webhook quando o receiver ainda não está pronto:

```json
{ "since": "2026-11-29T11:00:00Z", "limit": 100 }
```

A resposta traz `messages[]` em ordem cronológica e `next_since`; guarde `next_since` em uma
variável da automação e use como `since` na próxima execução (polling incremental). Só mensagens
**recebidas** aparecem; mídia recebida vem apenas como metadados (`media_mime`,
`media_filename`, `media_size`), sem o arquivo.

### Boas práticas de automação

- Em regra com gatilho `webhook_received`, sempre filtre `$webhook.type eq message.received`
  antes de responder (evita loop com recibos; veja [Evite loop](#3-evite-loop-de-respostas-condição-obrigatória-na-regra)).
- Comece com `z_get_status` antes de um lote grande; aborte se `whatsapp.state != "connected"`.
- Trate `429`/`503` com retentativa/backoff e `409`/`422` como erro definitivo.
- Não dispare a mesma mensagem para o mesmo número em rajada; agrupe e use intervalo.
- Registre o `id` retornado e consulte `z_get_message` para acompanhar entrega/leitura.

---

## Webhook de entrada

O gateway pode empurrar eventos para o woorkspace em vez de a automação fazer polling. O fluxo é:
gateway → `POST <GATEWAY_WEBHOOK_URL>` → receptor do woorkspace. Por padrão o gateway entrega
**somente `message.received`** (`webhook.test` é sempre entregue); a seção
[Evite loop de respostas](#3-evite-loop-de-respostas-condição-obrigatória-na-regra) explica por que
isso importa e qual condição a regra precisa ter.

### 1. Criar o receiver no woorkspace

No módulo de **Webhooks** (receptores de entrada) do woorkspace:

1. Crie um **receiver** de entrada.
2. Copie a URL exibida: `https://api.woorkspace.com.br/hooks/{receiverID}`.
3. Copie a chave bruta do receiver (`whk_...`, exibida **uma única vez** na criação; guarde-a com
   segurança — ela não é recuperada depois).
4. **Configure o contrato do receiver** — na prática isto **não é opcional**: o catálogo de campos
   disponível no editor de regras (e para o Copilot) no gatilho `webhook_received` (`$webhook.*`)
   vem do **contrato do receiver**. Com o contrato vazio o campo `webhook.type` não aparece e a
   condição não pode ser montada. Não dá para “descobrir” os campos pelos recebimentos: o
   woorkspace **não persiste o corpo** recebido (só o digest SHA-256). Cole este JSON no contrato:

   ```json
   {
     "fields": [
       { "name": "type", "type": "string", "required": true, "label": "Tipo do evento", "example": "message.received" },
       { "name": "id", "type": "string", "label": "ID do evento" },
       { "name": "occurred_at", "type": "string", "label": "Quando ocorreu" },
       { "name": "data", "type": "object", "label": "Dados do evento" },
       { "name": "data.id", "type": "string", "label": "ID da mensagem" },
       { "name": "data.type", "type": "string", "label": "Tipo da mensagem" },
       { "name": "data.text", "type": "string", "label": "Texto recebido" },
       { "name": "data.sender_phone", "type": "string", "label": "Telefone do remetente" },
       { "name": "data.sender_name", "type": "string", "label": "Nome do remetente" },
       { "name": "data.chat_jid", "type": "string", "label": "Chat (JID)" },
       { "name": "data.is_group", "type": "boolean", "label": "É grupo" },
       { "name": "data.media_mime", "type": "string", "label": "MIME da mídia" },
       { "name": "data.media_filename", "type": "string", "label": "Nome do arquivo" },
       { "name": "data.reply_to_id", "type": "string", "label": "Resposta a" }
     ]
   }
   ```

   Só `type` é obrigatório (todo evento do gateway o envia); os demais **precisam ser opcionais**
   porque, por exemplo, mídia sem legenda não envia `data.text`. Depois de salvar, recarregue a
   página do editor de regras (o catálogo fica em cache por sessão) para `$webhook.type` aparecer.

   Para `message.received`, `data` contém `id`, `chat_jid`, `chat_phone`, `sender_jid`,
   `sender_phone`, `sender_name`, `is_group`, `type`, `text`, `media_mime`, `media_filename`,
   `media_size`, `reply_to_id` e `timestamp` (struct `Inbound` em `internal/wa/manager.go`).

### 2. Configurar o gateway

```env
GATEWAY_WEBHOOK_URL=https://api.woorkspace.com.br/hooks/<receiverID>
GATEWAY_WEBHOOK_SECRET=<segredo-forte-compartilhado>
GATEWAY_WEBHOOK_HEADERS=X-Woo-Key=whk_...
GATEWAY_WEBHOOK_EVENTS=message.received
```

- URL e segredo andam juntos; o boot falha se a URL existir sem `GATEWAY_WEBHOOK_SECRET`.
- `GATEWAY_WEBHOOK_SECRET` é o segredo do **HMAC** (não é a `X-Woo-Key` do receiver).
- `GATEWAY_WEBHOOK_HEADERS` aceita `Nome=Valor` separados por vírgula ou quebra de linha e envia
  os cabeçalhos em **toda** entrega. É aqui que vai a `X-Woo-Key=whk_...`.
- Headers internos (`Content-Type`, `User-Agent`, `Host`, `Content-Length`, `Connection`,
  `Transfer-Encoding`, `X-Woo-Signature`, `X-Woo-Timestamp`, `X-Woo-Event`, `X-Woo-Delivery`) não
  podem ser sobrescritos; formato inválido (sem `=`, nome ou valor vazio) ou nome de header
  inválido derrubam o boot.
- `GATEWAY_WEBHOOK_EVENTS` define os eventos **automáticos** entregues. O padrão é
  `message.received`; os únicos valores aceitos são `message.received`, `message.receipt` e
  `connection.updated`; valor desconhecido derruba o boot. `webhook.test` é sempre entregue.
- Depois de alterar, faça **deploy/redeploy** do gateway.

Com o script de deploy, a sequência é:

```bash
# 1) receiver criado no woorkspace; guarde a whk_... mostrada uma única vez
export WOORKSPACE_WHATSAPP_WEBHOOK_URL="https://api.woorkspace.com.br/hooks/<receiverID>"
export WOORKSPACE_WHATSAPP_WEBHOOK_SECRET="<segredo-do-hmac>"
export WOORKSPACE_WHATSAPP_WEBHOOK_KEY="whk_..."
export WOORKSPACE_WHATSAPP_WEBHOOK_EVENTS="message.received"

# 2) grava GATEWAY_WEBHOOK_URL/SECRET/HEADERS/EVENTS no ambiente do serviço
python ops/dokploy/deploy.py env

# 3) aplica no container
python ops/dokploy/deploy.py deploy
```

O script **persiste** `webhook_url`, `webhook_secret`, `webhook_key` e `webhook_events` em
`ops/dokploy/state.local.json` quando eles são passados por ambiente em `env`/`apply`; depois
disso, as próximas execuções reutilizam os valores. Para trocar/rotacionar, reexporte e rode
`env` + `deploy`. Em instalação nova (sem application no Dokploy), use
`python ops/dokploy/deploy.py apply` com as variáveis — o `env` exige uma application já
existente. Veja [DEPLOY.md](DEPLOY.md).

### 3. Evite loop de respostas (condição obrigatória na regra)

O incidente real: uma regra `webhook_received` respondia à mensagem e, a cada resposta, o gateway
gerava um recibo de entrega/leitura (`message.receipt`); o recibo era entregue no webhook,
disparava a regra de novo e ela respondia outra vez — ~86 mensagens e 170+ webhooks em minutos.

**Regra de ouro:** na regra do woorkspace com gatilho `webhook_received`, adicione a condição
`$webhook.type` **eq** `message.received` (ou equivalente na interface). Faça isso **mesmo com o
filtro padrão do gateway** (`GATEWAY_WEBHOOK_EVENTS=message.received`): é defesa em profundidade e
protege contra mudanças futuras de configuração.

Ciclo a evitar:

```
regra responde → gateway envia → WhatsApp gera recibo (message.receipt)
      ▲                                      │
      │                                      ▼
      └──────── webhook dispara a regra ◄── receptor entrega message.receipt
```

- `GATEWAY_WEBHOOK_EVENTS` padrão entrega **somente `message.received`**; recibos e
  `connection.updated` ficam desligados. É o principal freio do loop.
- Receber `message.receipt` é **opt-in**: só habilite
  (`GATEWAY_WEBHOOK_EVENTS=message.received,message.receipt`) com um **receiver e uma regra
  separados**, filtrando `$webhook.type eq message.receipt` e sem resposta automática.
- O gateway também ignora ecos da própria conta (mensagem `isFromMe`, self-chat e endereço
  alternativo LID) — mas isso não substitui a condição `$webhook.type`.
- `webhook.test` é **sempre** entregue, mesmo fora da lista: regras não devem responder a ele.
- Se o loop já estiver acontecendo: **desligue/pause a regra no woorkspace imediatamente**,
  confira os contadores e siga o runbook em
  [OPERAÇÃO › Loop de respostas](OPERACAO.md#76-loop-de-respostas-mensagens-em-rajada).
- Recibos já enfileirados antes do filtro **continuam** na fila e podem ser entregues; mantenha a
  regra desligada até `webhooks_pending` zerar.

### 4. Fluxo direto (sem relay)

Com a `X-Woo-Key` configurada, o gateway entrega direto no receptor de entrada do woorkspace:

```
POST https://api.woorkspace.com.br/hooks/{receiverID}
X-Woo-Key: whk_...            (de GATEWAY_WEBHOOK_HEADERS)
X-Woo-Signature: sha256=...   (HMAC do segredo)
X-Woo-Timestamp: 1700000000
X-Woo-Delivery: whd_...       (dedupe estável)
X-Woo-Event: message.received
```

O receptor valida a `X-Woo-Key`, processa o evento e grava um **receipt**; a dedupe é feita por
`X-Woo-Delivery`. Se preferir não expor receiver, a alternativa continua sendo `list_inbox` por
polling.

### 5. Validar a assinatura (recomendado em receptores próprios)

O gateway assina `HMAC-SHA256(secret, <timestamp> + "." + <corpo bruto>)` e envia
`X-Woo-Signature: sha256=<hex>`. Exemplo em Python:

```python
import hashlib
import hmac
import time

def assinatura_valida(secret: str, timestamp: str, signature: str, body: bytes) -> bool:
    # Rejeita replay: aceite, por exemplo, no máximo 5 minutos de diferença.
    try:
        if abs(time.time() - int(timestamp)) > 300:
            return False
    except ValueError:
        return False
    expected = "sha256=" + hmac.new(
        secret.encode("utf-8"),
        timestamp.encode("utf-8") + b"." + body,
        hashlib.sha256,
    ).hexdigest()
    return hmac.compare_digest(expected, signature)
```

Use o **corpo bruto** (bytes recebidos), antes de qualquer parse/reescrita de JSON. Rejeite
timestamp muito antigo ou muito futuro (proteção contra replay) e compare em tempo constante.

A `X-Woo-Key` é a autenticação primária do receptor; a assinatura é uma camada extra que prova
que o corpo partiu de quem conhece `GATEWAY_WEBHOOK_SECRET`. No receptor do woorkspace, a chave é
validada pelo módulo de Webhooks; em receptores próprios, valide as duas coisas.

### 6. Eventos e envelope

```json
{
  "id": "whe_9f1c...",
  "type": "message.received",
  "occurred_at": "2026-11-29T12:00:00Z",
  "data": { "...": "..." }
}
```

| `type` | `data` | Entrega padrão | Uso típico |
| --- | --- | --- | --- |
| `message.received` | `id`, `chat_jid`, `chat_phone`, `sender_jid`, `sender_phone`, `sender_name`, `is_group`, `type`, `text`, `media_mime`, `media_filename`, `media_size`, `reply_to_id`, `timestamp` | **sim** | Disparar resposta/atendimento; ignorar grupos se não fizer sentido |
| `message.receipt` | `message_ids[]`, `type` (`delivered`/`read`/`played`), `chat_jid`, `participant`, `timestamp` | não (opt-in) | Atualizar status de entrega/leitura; use receiver/regra separados |
| `connection.updated` | snapshot da sessão (`state`, `connected`, `logged_in`, `phone`, `last_error`, ...) | não (opt-in) | Alertar quando o número cair |
| `webhook.test` | `message`, `sent_at` | **sempre** | Validar a ponta a ponta; regras não devem responder a ele |

`message.receipt` só chega se estiver em `GATEWAY_WEBHOOK_EVENTS`. Habilitar recibos em uma regra
que responde mensagens fecha o ciclo resposta → recibo → webhook → resposta; veja
[Evite loop de respostas](#3-evite-loop-de-respostas-condição-obrigatória-na-regra).

Deduplicação: use **`X-Woo-Delivery`** como chave estável (o gateway a deriva do corpo; reenvios da
mesma entrega mantêm o valor). O `id` do envelope identifica o evento, mas um novo evento tem novo
`id`. O receptor do woorkspace já deduplica por `X-Woo-Delivery` quando presente.

Fila e retentativa (lado do gateway): entrega a cada 2 s, até **8 tentativas** com backoff
5 s → 20 min; depois disso o evento é descartado com erro registrado. Entregas concluídas são
purgadas após 7 dias. Acompanhe `counters.webhooks_pending` em `z_get_status`.

### 7. Testar a ponta a ponta

```bash
curl -s -X POST -H "X-API-Key: $KEY" "$BASE/api/v1/webhooks/test" | jq
# { "data": { "enqueued": true } }
```

- `409 CONFLICT` = webhook desligado (falta `GATEWAY_WEBHOOK_URL`/`GATEWAY_WEBHOOK_SECRET`);
- o evento `webhook.test` é **sempre** entregue, mesmo que não esteja em
  `GATEWAY_WEBHOOK_EVENTS`;
- o evento deve chegar ao receiver em poucos segundos;
- no receptor do woorkspace, confira os headers (`X-Woo-Key`, `X-Woo-Signature`,
  `X-Woo-Delivery`) e o **receipt** gravado pelo módulo de Webhooks;
- se o receptor aceitou (`2xx`), `counters.webhooks_pending` deve voltar a zero;
- falha transitória (ex.: HTTP `502`) **retenta**: backoff de 5 s → 20 min, até 8 tentativas.
  É normal um `webhook.test` falhar 2 vezes e ser entregue na 3ª; acompanhe
  `counters.webhooks_pending` e os logs `webhook falhou; reagendado`/`webhook entregue`.

---

## Fluxo de mensagens recebidas

```
Cliente → WhatsApp → gateway (whatsmeow)
                        │ grava app_message (direction=in)
                        │ enfileira app_webhook_outbox (message.received)
                        ▼
     POST GATEWAY_WEBHOOK_URL  (X-Woo-Key, X-Woo-Signature, X-Woo-Delivery)
                        │
              ┌─────────┴──────────┐
              ▼                    ▼
      receptor do woorkspace  (alternativa)
      valida X-Woo-Key +      automação chama list_inbox
      assinatura; receipt
              │                    │
              └────────► automação do woorkspace ◄───────┘
                              │
                              ▼
                  resposta: send_text/send_link/...
```

O gateway **não responde automaticamente** a mensagens recebidas: quem decide se/como responder é
a automação do woorkspace. Também não baixa mídia recebida (só metadados); se a automação precisar
do arquivo, isso exige outro canal/fluxo.

Boas práticas de consumo:

- valide a assinatura e o timestamp antes de processar;
- deduplique por `X-Woo-Delivery`;
- trate `message.received` com `is_group: true` separadamente;
- use `reply_to_id` para encadear respostas quando o cliente respondeu a uma mensagem sua;
- limite respostas automáticas (evite loop/perfil de spam);
- se o cliente pedir para não receber mais, registre opt-out e pare.

---

## Regenerar e validar o manifesto

Sempre que o OpenAPI mudar (`internal/api/openapi.yaml`), o manifesto precisa ser regenerado e
validado com o **lint real** do woorkspace. O repositório traz a ferramenta:

- [`ops/woorkspace-lint/main.go.txt`](../ops/woorkspace-lint/main.go.txt) — importador
  `openapi.Convert` + `domain.DecodeManifest` + validação das amostras `output` (o Makefile copia
  o conteúdo para `woorkspace-backend/tools/openapi-check/main.go` antes de executar);
- [`ops/samples.json`](../ops/samples.json) — respostas de exemplo por operação;
- [`ops/build_integration_manifest.py`](../ops/build_integration_manifest.py) — aplica identidade
  visual/nome do segredo ao manifesto gerado.

### Com o Makefile (recomendado)

```bash
# O checkout do woorkspace-backend deve estar em ../wkspace/woorkspace-backend
# (ou ajuste: make integration-verify WOORKSPACE=/caminho/woorkspace-backend)
make integration-verify
```

O alvo copia o verificador para `woorkspace-backend/tools/openapi-check`, roda o importador e o
lint do domínio e valida `ops/samples.json` contra os schemas `output`. Falha se o OpenAPI ou o
manifesto deixarem de ser aceitos.

### Regenerar o manifesto

```bash
mkdir -p ../wkspace/woorkspace-backend/tools/openapi-check
cp ops/woorkspace-lint/main.go.txt ../wkspace/woorkspace-backend/tools/openapi-check/main.go

cd ../wkspace/woorkspace-backend
go run ./tools/openapi-check \
  -doc ../../woorkspace-whatsapp/internal/api/openapi.yaml \
  -out /tmp/woorkspace-whatsapp-base.json \
  -manifest ../woorkspace-whatsapp/integrations/woorkspace-integration.json \
  -samples ../woorkspace-whatsapp/ops/samples.json

cd ../../woorkspace-whatsapp
python ops/build_integration_manifest.py \
  /tmp/woorkspace-whatsapp-base.json \
  integrations/woorkspace-integration.json

make integration-verify   # valida o resultado final
```

Depois de alterar o manifesto/OpenAPI, **atualize o contrato na integração** (veja
[Atualizar o contrato](#atualizar-o-contrato-da-integração-existente)), confira o segredo
`WHATSAPP_API_KEY`/`base_url` e inicie uma **nova conversa** com o Copilot.

---

## Troubleshooting da integração

| Sintoma | Causa provável | O que fazer |
| --- | --- | --- |
| Importação por URL falha | Woorkspace não alcança o gateway, TLS inválido ou URL errada | Teste `curl https://<host>/openapi.yaml` de fora; confira o certificado; importe o JSON do manifesto como alternativa |
| Operações faltando/apenas algumas | Contrato salvo antigo | Clique em **Atualizar contrato** (ou peça ao Copilot); confira se o domínio em `servers[0].url`/`source_url` é o correto |
| **Atualizar contrato** pediu arquivo | Integração criada a partir de JSON/manifesto (sem `source_url`) | Envie o arquivo novo (`.json`, `.yaml` ou `.yml`): OpenAPI ou manifesto `integration/v1`. Se quiser o modo automático, importe uma integração por URL para gravar `source_url` |
| **Atualizar contrato** atualizou sozinho | Integração importada por URL (tem `source_url` salvo) | Confirme a atualização e abra uma **nova conversa**; o `source_url` aparece no DTO de detalhe da integração |
| Copilot/integração não vê uma operação nova (ex.: `send_media`) | Brief truncado, conversa antiga ou contrato não atualizado | Clique em **Atualizar contrato** (ou peça ao Copilot `integration.sync_openapi`) e abra uma **nova conversa**; confira os inputs da operação; para ver todas, use `integration.list`/editor de automação |
| `401 UNAUTHORIZED` no teste | Segredo ausente/nome errado/valor diferente | Confira o segredo `WHATSAPP_API_KEY`; compare com `GATEWAY_API_KEYS`; veja `request_id` nos logs |
| `409 WHATSAPP_NOT_PAIRED` | Número não pareado | Abra `/ui`, escaneie o QR ou use `/api/v1/pairing/phone` |
| `503 WHATSAPP_NOT_CONNECTED` | Sessão pareada, mas offline | Aguarde a reconexão automática; verifique `/api/v1/status` e logs; se persistir, pareie de novo |
| `INPUT_INVALID: Entrada inválida` no teste da operação | Schema da integração antigo/incompatível: campo desconhecido (ex.: `content` antes desta versão), `type` inválido/ausente em versão antiga, ou `to` ausente | Clique em **Atualizar contrato** (ou peça ao Copilot) e confira os inputs permitidos: `to`, `type` (opcional, default `document`), `url`, `artifact_url`, `base64`, `content`, `mimetype`, `filename`, `caption`. Os inputs são **fechados**: qualquer typo/campo extra falha |
| `422 VALIDATION` | Campo desconhecido, telefone inválido, texto vazio, tipo de mídia inválido | Corrija o payload; o gateway rejeita campos não previstos no schema |
| `429 RATE_LIMITED` | Limite local (240/min global e por chave) ou `rate_limit_per_min` do manifesto/runner | Respeite `Retry-After`; reduza volume; use `send_bulk` com intervalo |
| `413 PAYLOAD_TOO_LARGE` | Mídia/base64/`content` acima do limite | Use arquivo ≤ 16 MiB, base64 ≤ 3 MiB e `content` ≤ 2 MiB; prefira `url` |
| `502 UPSTREAM_UNAVAILABLE` | Falha ao baixar/decodificar mídia | Confira URL https pública/status do host; pode ser retentável |
| Timeout na operação | Chamada passou do `timeout_ms` da operação (8–15 s; `send_media`/`send_bulk` têm 15 s) | Use mídia menor/link; para lotes, divida em lotes menores |
| Webhook retorna 401 | `X-Woo-Key` ausente/errada em `GATEWAY_WEBHOOK_HEADERS`, receiver revogado/desabilitado ou URL de outro receiver | Confira a chave `whk_...` no header, a URL e o estado do receiver; se a chave foi perdida, recrie o receiver e atualize o header |
| Webhook não chega | URL/segredo/`X-Woo-Key` ausentes ou receiver fora do ar | Teste com `webhooks/test`; confira `GATEWAY_WEBHOOK_URL`, `GATEWAY_WEBHOOK_SECRET`, `GATEWAY_WEBHOOK_HEADERS` e `webhooks_pending` |
| Mensagens em rajada/loop | Regra `webhook_received` sem condição, respondendo também a `message.receipt` | Desligue a regra, mantenha `GATEWAY_WEBHOOK_EVENTS=message.received` e adicione `$webhook.type eq message.received`; veja [OPERAÇÃO › Loop de respostas](OPERACAO.md#76-loop-de-respostas-mensagens-em-rajada) |
| Eventos duplicados | Retentativa/entrega “at least once” | Deduplique por `X-Woo-Delivery` |
| Mensagem recebida não aparece | `since` avançado, ou mensagem de grupo/broadcast ignorada | Revise o filtro; consulte sem `since` e confira `is_group` |

> **Nunca cole a API key no chat do Copilot.** O segredo `WHATSAPP_API_KEY` deve ficar apenas no
> segredo da integração; o Copilot recusa e alerta sobre vazamento. Se a chave tiver sido exposta
> em uma conversa/chat, considere-a vazada e **rotacione** seguindo
> [OPERAÇÃO › Rotação de segredos](OPERACAO.md#6-rotação-de-segredos).

---

## Checklist de ativação

- [ ] Gateway online por HTTPS (`/healthz`, `/openapi.yaml` acessíveis).
- [ ] Número pareado (`z_get_status` com `state: connected`).
- [ ] Integração com **11 operações** (`z_*`, `artifact_url`, `content`), contrato atualizado.
- [ ] Nova conversa iniciada com o Copilot após atualizar o contrato.
- [ ] Segredo `WHATSAPP_API_KEY` configurado e testado.
- [ ] `send_text` de teste chegou ao celular.
- [ ] Regra de resposta (`webhook_received`) com condição `$webhook.type` **eq**
  `message.received` (mesmo com o filtro padrão do gateway).
- [ ] Automação de lembrete/cobrança configurada com opt-in.
- [ ] (`opcional`) Receiver de webhook configurado com `X-Woo-Key` via
  `GATEWAY_WEBHOOK_HEADERS` e `webhook.test` recebido/validado.
- [ ] (`opcional`) `list_inbox` configurado como fallback.
- [ ] Logs e `counters.webhooks_pending` monitorados ([OPERAÇÃO](OPERACAO.md)).
