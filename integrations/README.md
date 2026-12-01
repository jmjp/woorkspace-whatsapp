# integrations/

Artefatos que tornam o `woorkspace-whatsapp` uma integração do módulo de **Integrações** do
woorkspace. O contrato é `integration/v1`; o **OpenAPI** servido pelo gateway
(`/openapi.yaml`) é a origem, e o manifesto abaixo é o resultado compilado/validado que o
woorkspace importa.

## Arquivos

| Arquivo | O que é |
| --- | --- |
| `woorkspace-integration.json` | Manifesto `integration/v1` com **11 operações**, `base_url` de produção, autenticação `api_key` no header `X-API-Key` e segredo `WHATSAPP_API_KEY` |

O manifesto **não contém segredos**: `WHATSAPP_API_KEY` é apenas o nome do segredo que deve ser
criado/configurado no woorkspace com o valor de uma chave de `GATEWAY_API_KEYS`.

Manifesto resumido:

```json
{
  "abi": "integration/v1",
  "slug": "woorkspace-whatsapp-whatsmeow",
  "name": "woorkspace WhatsApp (whatsmeow)",
  "version": "1.0.0",
  "base_url": "https://whatsapp.13.140.236.19.sslip.io",
  "auth": {
    "type": "api_key",
    "header": "X-API-Key",
    "secrets": [
      { "name": "WHATSAPP_API_KEY", "label": "API key do gateway (X-API-Key)", "required": true }
    ]
  },
  "brand": { "color": "#25D366", "license": "own", "homepage": "https://woorkspace.com.br" }
}
```

## As 11 operações

| Operação | Método e rota | Uso |
| --- | --- | --- |
| `check_number` | `GET /api/v1/contacts/check` | número tem WhatsApp? |
| `list_inbox` | `GET /api/v1/inbox` | mensagens recebidas (polling) |
| `send_bulk` | `POST /api/v1/messages/bulk` | lote (até 50) |
| `send_link` | `POST /api/v1/messages/link` | cobranças/links |
| `send_media` | `POST /api/v1/messages/media` | imagem/vídeo/áudio/documento; aceita `url`, `artifact_url`, `base64` ou `content` inline; `type` default `document` |
| `send_text` | `POST /api/v1/messages/text` | lembretes/avisos |
| `z_get_message` | `GET /api/v1/messages/{id}` | status e recibos |
| `z_get_pairing` | `GET /api/v1/pairing` | estado do pareamento/QR |
| `z_start_pairing` | `POST /api/v1/pairing/start` | reiniciar QR |
| `z_get_status` | `GET /api/v1/status` | diagnóstico da conexão e contadores |
| `z_test_webhook` | `POST /api/v1/webhooks/test` | testar entrega de webhook |

A ordem acima é a ordem do `op_id` e a que o **brief do Copilot** vê. O brief entrega no máximo
**6 operações por integração** e não avisa quando trunca (`briefOperationLimit` no
`woorkspace-backend`); por isso as operações administrativas têm prefixo `z_` e ficam depois das 6
de automação — incluindo `send_media`, que antes ficava de fora. As **rotas HTTP e os labels não
mudaram**, só os IDs. Para ver todas as operações, use `integration.list` ou o editor de
automação; após atualizar o contrato, inicie uma **nova conversa** com o Copilot.

Cada operação declara `output` com o envelope `{ "data": ... }`, um `timeout_ms` e um
`rate_limit_per_min` aplicado pelo runner do woorkspace. Valores atuais:

- `timeout_ms`: `check_number`/`list_inbox`/`send_link`/`send_text` = 10 s; `send_media`/
  `send_bulk` = 15 s; `z_get_message`/`z_get_pairing`/`z_start_pairing`/`z_get_status`/
  `z_test_webhook` = 8 s;
- `rate_limit_per_min`: 60 no check/texto/link, 120 no inbox e `z_get_message`, 6 no lote, 20 em
  mídia, 30 em `z_get_status`, 10 em `z_get_pairing`, 3 em `z_start_pairing` e 5 em
  `z_test_webhook`.

`send_media` aceita `artifact_url` como alias de `url` — é o campo injetado por
`deliver_artifact` (URL pré-assinada, 30 min) — e `content` (texto/HTML inline, até 2 MiB, acima
disso `413 PAYLOAD_TOO_LARGE`). Inputs: `to` (**único obrigatório**), `type?` (default
`document`), `url`, `artifact_url`, `base64`, `content`, `mimetype?`, `filename?`, `caption?`.

As operações de **pareamento por código** e **logout** não fazem parte da integração (são
operacionais, via `/ui` ou curl). O detalhamento de timeouts/limites está em
[`../docs/INTEGRACAO-WOORKSPACE.md`](../docs/INTEGRACAO-WOORKSPACE.md).

## Como o manifesto é produzido

1. O **openapi.yaml** de `internal/api/openapi.yaml` é convertido pelo **próprio importador do
   módulo de Integrações** do woorkspace (`openapi.Convert`);
2. o resultado é validado pelo lint do domínio (`domain.DecodeManifest`);
3. as respostas de exemplo de [`../ops/samples.json`](../ops/samples.json) são validadas contra os
   schemas `output`;
4. [`../ops/build_integration_manifest.py`](../ops/build_integration_manifest.py) aplica ao
   manifesto final metadados que o OpenAPI não expressa (cor da marca, `license`, nome/label do
   segredo).

A ferramenta que roda os passos 1–3 fica em
[`../ops/woorkspace-lint/main.go.txt`](../ops/woorkspace-lint/main.go.txt) e é executada **dentro
do checkout do woorkspace-backend**, porque usa os pacotes reais do módulo. A extensão `.txt`
evita que o `go vet ./...`/`go test ./...` deste repositório tente compilar um `package main` que
importa pacotes do woorkspace; o Makefile copia o conteúdo como `main.go` para o backend.

### Verificar

```bash
# a partir de woorkspace-whatsapp/
# checkout do woorkspace-backend em ../wkspace/woorkspace-backend (ou ajuste WOORKSPACE=...)
make integration-verify
```

Saída esperada: `OpenAPI OK: 11 operações ...`, `manifesto OK: 11 operações compiladas` e
`amostras OK: ...`. Qualquer falha (operação nova sem schema, `output` inválido, timeout fora da
faixa `500..15000`, ID duplicado etc.) interrompe o comando.

### Regenerar

```bash
mkdir -p ../wkspace/woorkspace-backend/tools/openapi-check
cp ops/woorkspace-lint/main.go.txt ../wkspace/woorkspace-backend/tools/openapi-check/main.go

cd ../wkspace/woorkspace-backend
go run ./tools/openapi-check \
  -doc ../../woorkspace-whatsapp/internal/api/openapi.yaml \
  -out /tmp/woorkspace-whatsapp-base.json

cd ../../woorkspace-whatsapp
python ops/build_integration_manifest.py \
  /tmp/woorkspace-whatsapp-base.json \
  integrations/woorkspace-integration.json

make integration-verify
```

Depois de regenerar, **atualize o contrato na integração** do woorkspace (botão **Atualizar
contrato** ou Copilot `integration.sync_openapi` para OpenAPI) e confira o `base_url` e o segredo
`WHATSAPP_API_KEY`. Passo a passo completo:
[`../docs/INTEGRACAO-WOORKSPACE.md`](../docs/INTEGRACAO-WOORKSPACE.md).

## Importar no woorkspace

- **Por URL:** importe `https://<domínio>/openapi.yaml` (o importador deriva o `base_url` de
  `servers[0].url`; a URL base pode ser sobrescrita na importação).
- **Pelo JSON:** cole o conteúdo de `woorkspace-integration.json` ao criar a integração.

Se a integração já existe, use o botão **Atualizar contrato** (ou peça ao Copilot
`integration.sync_openapi` para OpenAPI). O fluxo depende da origem:

- **Com `source_url`** (importada por URL): atualização automática em 1 clique via
  `POST .../sync-openapi` com `{}`; mantém id, slug/nome, auth/segredos (`WHATSAPP_API_KEY`),
  variáveis e políticas por operação, e atualiza `operations`/`base_url`/`version`/`description`.
- **Sem `source_url`** (criada a partir de JSON/manifesto): o modal pede um arquivo
  `.json`/`.yaml`/`.yml`. Se for **OpenAPI**, o frontend envia `POST .../sync-openapi` com
  `{ "document": "<texto>" }` e aplica o mesmo merge seguro (YAML suportado). Se for **manifesto
  `integration/v1`** (JSON com array `operations`), o frontend envia
  `PUT /api/v1/workspaces/{ws}/integrations/{id}` com o manifesto completo (substituição in-place,
  mantém id e segredos declarados). JSON inválido/sem `operations` é recusado no modal, sem
  chamada à API.

O hint do modal: “Integrações importadas por URL sincronizam sozinhas; as criadas com
JSON/manifesto pedem o arquivo novo.”

Os inputs da integração são **fechados** (`additionalProperties: false`), então mudanças de
schema (ex.: `content` em `send_media`) exigem essa atualização; campos desconhecidos falham na
automação. Depois inicie uma **nova conversa** com o Copilot e confira os inputs da operação — o
brief é montado por turno e conversas antigas podem manter os IDs/operações velhas. Reimportar
manualmente/substituir o manifesto **continua possível**, mas não é necessário. Passo a passo:
[`../docs/INTEGRACAO-WOORKSPACE.md`](../docs/INTEGRACAO-WOORKSPACE.md).

## Domínio e versionamento

- `base_url` deve ser a URL pública HTTPS do gateway. Se o domínio mudar, atualize **também**
  `servers[0].url` em `internal/api/openapi.yaml`, regenere o manifesto e **atualize o contrato**
  na integração existente
  ([`../docs/DEPLOY.md#mudança-de-domínio`](../docs/DEPLOY.md#mudança-de-domínio)).
- `version` acompanha o contrato (`1.0.0`). Mudanças incompatíveis em campos de entrada/saída
  devem subir a versão e ser coordenadas com as automações.
- O manifesto é versionado junto com o gateway: a mesma revisão de código deve servir o OpenAPI e
  o manifesto consistentes. Rode `make integration-verify` no CI/antes do deploy.

## Segurança

- Nunca coloque a API key do gateway no manifesto ou no repositório; o manifesto só declara o
  **nome** do segredo (`WHATSAPP_API_KEY`).
- Trate o manifesto como público: ele descreve rotas e schemas, não credenciais.
- A chave `X-Woo-Key` do receiver de webhooks do woorkspace **não** fica no manifesto: ela é
  configurada no gateway via `GATEWAY_WEBHOOK_HEADERS=X-Woo-Key=whk_...` (veja
  [`../docs/INTEGRACAO-WOORKSPACE.md#webhook-de-entrada`](../docs/INTEGRACAO-WOORKSPACE.md#webhook-de-entrada)).
- O filtro padrão do webhook entrega apenas `message.received`. Habilitar `message.receipt` sem
  condição `$webhook.type` na regra causa loop de respostas; mantenha recibos como opt-in e em
  receiver/regra separados.
- A importação por URL faz o woorkspace baixar o documento; mantenha o endpoint `/openapi.yaml`
  disponível e com TLS válido.
