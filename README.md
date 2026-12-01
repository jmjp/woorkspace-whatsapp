# woorkspace-whatsapp

Gateway de WhatsApp próprio do **woorkspace**, escrito em **Go 1.27** sobre a biblioteca
[`go.mau.fi/whatsmeow`](https://github.com/tulir/whatsmeow) (WhatsApp Web multidispositivo).
É um **projeto separado do monorepo woorkspace**: sobe como serviço próprio (Dokploy), expõe
uma API HTTP autenticada por API key e é importado pelo **módulo de Integrações** do
woorkspace como uma integração `integration/v1`.

Serve para a fase de testes do módulo de Integrações: **lembretes, cobranças e links** enviados
pela automação do woorkspace, sem depender da API oficial do WhatsApp.

> ⚠️ **API não oficial.** O whatsmeow usa o protocolo do WhatsApp Web, que não é uma API
> pública suportada. O uso está sujeito aos Termos de Serviço do WhatsApp e existe **risco real
> de banimento do número**. Use um **chip dedicado**, volume moderado e nunca spam. Leia
> [Segurança e limitações](#segurança-e-limitações) antes de colocar em produção.

---

## Visão geral

| Item | Valor |
| --- | --- |
| Nome | `woorkspace-whatsapp` |
| Módulo Go | `github.com/jmjp/woorkspace-whatsapp` |
| Linguagem | Go 1.27 |
| Biblioteca WhatsApp | `go.mau.fi/whatsmeow` (API não oficial) |
| HTTP | `:8080` — API em `/api/v1/*`, painel em `/ui`, OpenAPI em `/openapi.yaml` |
| Autenticação | header `X-API-Key` (ou `Authorization: Bearer <chave>`) |
| Sessão | SQLite em `GATEWAY_DATA_DIR` (`whatsmeow.db` + `gateway.db`) |
| Pareamento | QR em `/ui` ou código de 8 dígitos (`POST /api/v1/pairing/phone`) |
| Webhook de saída | eventos assinados com HMAC-SHA256, fila durável e retentativa |
| Deploy | Dokploy na VPS `13.140.236.19`, domínio `https://whatsapp.13.140.236.19.sslip.io` |
| Destino no woorkspace | módulo de Integrações (ação “operação de integração”) |

O gateway faz três coisas:

1. **Mantém uma sessão de WhatsApp** de um número dedicado, pareado uma única vez.
2. **Envia mensagens** (texto, link, mídia e lote) a pedido da automação do woorkspace.
3. **Recebe mensagens/recibos** do WhatsApp e os entrega ao woorkspace por **webhook de
   entrada** (`POST /hooks/{receiverID}`), com assinatura e deduplicação.

---

## Arquitetura e fluxo

```
┌────────────────────────────────┐                                    ┌──────────────────────────────┐
│ woorkspace                     │      HTTPS · X-API-Key             │ woorkspace-whatsapp          │
│ automação                      │ ─────────────────────────────────▶ │ gateway Go :8080             │
│  ação "operação de integração" │      OpenAPI /openapi.yaml         │  ├─ /api/v1/*  (API key)     │
│  (11 operações importadas)     │                                    │  ├─ /ui        (pareamento)  │
└────────────────────────────────┘                                    │  └─ /healthz · /readyz       │
                                                                      └──────────────┬───────────────┘
                                                                                     │ whatsmeow
                                                                                     │ (WhatsApp Web)
                                                                                     ▼
                                                                              ┌──────────────┐
                                                                              │  WhatsApp    │
                                                                              │  (celular)   │
                                                                              └──────┬───────┘
                                                                                     │ evento
                                                                                     ▼
┌────────────────────────────────┐      POST /hooks/{receiverID}      ┌──────────────────────────────┐
│ woorkspace                     │ ◀───────────────────────────────── │ webhook de saída             │
│ webhook de entrada (receiver)  │   X-Woo-Key · X-Woo-Signature       │  fila SQLite + retry         │
│ dedupe por X-Woo-Delivery      │   X-Woo-Delivery                    │  até 8 tentativas            │
└────────────────────────────────┘                                    └──────────────────────────────┘
```

Fluxo de saída (woorkspace → WhatsApp):

1. A automação executa a ação **“operação de integração”** apontando para uma das 11 operações.
2. O runner do woorkspace chama o gateway com `X-API-Key`.
3. O gateway valida, formata e envia pelo WhatsApp via whatsmeow.
4. A resposta segue o envelope `{"data": ...}` e o runner valida contra o schema `output`.

Fluxo de entrada (WhatsApp → woorkspace):

1. O celular recebe uma mensagem.
2. O gateway grava em `gateway.db` e enfileira o evento `message.received`.
3. O dispatcher entrega por POST no receiver do woorkspace, assinado com HMAC.
4. Em caso de falha, a fila durável retenta com backoff (5 s → 20 min, até 8 tentativas).
5. Alternativa ao webhook: a operação `list_inbox` faz polling incremental com `since`/`next_since`.

---

## Requisitos

- **Go 1.27** (build local) e **make**; ou
- **Docker** + Docker Compose (caminho mais simples para rodar local);
- Um **número de WhatsApp dedicado** para o gateway (recomendado: chip novo, não o número
  principal da empresa);
- Um servidor com Docker + Dokploy para produção (a VPS atual é `13.140.236.19`);
- Acesso ao módulo de Integrações do woorkspace para importar o OpenAPI/manifesto.

---

## Quickstart local

### Opção A — Docker Compose (recomendada)

```bash
git clone https://github.com/jmjp/woorkspace-whatsapp.git
cd woorkspace-whatsapp

cp .env.example .env

# Gere uma API key forte e coloque em GATEWAY_API_KEYS no .env
openssl rand -hex 24
# edite .env: GATEWAY_API_KEYS=<valor gerado>

docker compose up -d --build
docker compose logs -f gateway
```

Abra **http://localhost:8080/ui**, cole a mesma API key, clique em **Salvar** e escaneie o QR
no celular em *WhatsApp → Dispositivos conectados → Conectar dispositivo*.

### Opção B — Go local

```bash
cp .env.example .env
# edite .env: GATEWAY_API_KEYS=... e GATEWAY_DATA_DIR=./data (evita gravar em /data)

set -a; . ./.env; set +a   # Linux/macOS (bash/zsh)
make run
```

No PowerShell (Windows), defina as variáveis explicitamente — o binário **não** lê `.env`
sozinho (quem carrega o `.env` é o Docker Compose):

```powershell
$env:GATEWAY_API_KEYS = "sua-chave-com-16-ou-mais-caracteres"
$env:GATEWAY_DATA_DIR = ".\data"
$env:GATEWAY_AUTO_PAIR = "true"
go run ./cmd/whatsapp-gateway
```

Se `GATEWAY_API_KEYS` não estiver definida, o processo **falha no boot** com mensagem clara
(é intencional: nunca subir sem autenticação).

### Primeiro teste

```bash
# Defina KEY com a primeira chave de GATEWAY_API_KEYS
KEY="sua-api-key"

curl -s http://localhost:8080/healthz
# {"data":{"status":"ok","version":"dev"}}

curl -s -H "X-API-Key: $KEY" http://localhost:8080/api/v1/status | jq
curl -s -H "X-API-Key: $KEY" \
  -H 'Content-Type: application/json' \
  -d '{"to":"5511999998888","text":"Teste do gateway woorkspace"}' \
  http://localhost:8080/api/v1/messages/text | jq
```

Se aparecer `WHATSAPP_NOT_PAIRED`/`WHATSAPP_NOT_CONNECTED`, conclua o pareamento primeiro
(veja [Como parear](#como-parear)).

---

## Configuração

Todas as variáveis vêm do ambiente. A referência pronta para copiar é o
[`.env.example`](.env.example); no Dokploy elas vão na aba **Environment** do serviço.

| Variável | Padrão | Obrigatória | Descrição |
| --- | --- | --- | --- |
| `GATEWAY_ADDR` | `:8080` | não | Endereço HTTP de escuta |
| `GATEWAY_DATA_DIR` | `./data` (`/data` na imagem) | não | Diretório persistente (sessão + banco) |
| `GATEWAY_LOG_LEVEL` | `info` | não | `debug`, `info`, `warn` ou `error` (logs em JSON) |
| `GATEWAY_API_KEYS` | — | **sim** | Uma ou mais chaves separadas por vírgula; cada uma com **≥ 16 caracteres**. A mesma chave vira o segredo `WHATSAPP_API_KEY` no woorkspace |
| `GATEWAY_AUTO_PAIR` | `true` | não | Inicia o fluxo de QR no boot quando não há sessão |
| `GATEWAY_PUBLIC_BASE_URL` | vazio (o `.env.example` sugere a URL de produção) | não | URL pública usada em logs/documentação. **Não** reescreve o OpenAPI embutido (veja [domínio](#deploy)) |
| `GATEWAY_WEBHOOK_URL` | vazio | não | URL do receiver de webhooks do woorkspace. Vazio = webhook desligado |
| `GATEWAY_WEBHOOK_SECRET` | vazio | **se houver URL** | Segredo do HMAC das entregas (`X-Woo-Signature`). O boot falha se a URL existir sem segredo |
| `GATEWAY_WEBHOOK_HEADERS` | vazio | não | Cabeçalhos extras `Nome=Valor` (separados por vírgula ou quebra de linha) enviados em **toda** entrega. Use `X-Woo-Key=whk_...` para o receptor do woorkspace. Headers internos (`Content-Type`, `User-Agent`, `Host`, `Content-Length`, `Connection`, `Transfer-Encoding`, `X-Woo-Signature`, `X-Woo-Timestamp`, `X-Woo-Event`, `X-Woo-Delivery`) não podem ser sobrescritos |
| `GATEWAY_WEBHOOK_EVENTS` | `message.received` | não | Lista separada por vírgula dos eventos entregues automaticamente: `message.received`, `message.receipt`, `connection.updated`. `webhook.test` é **sempre** entregue. Valor desconhecido derruba o boot. Incluir `message.receipt` sem condição na regra causa loop de respostas (ver [webhook](#webhook-de-saída)) |
| `GATEWAY_MAX_MEDIA_BYTES` | `16777216` (16 MiB) | não | Teto de mídia; faixa aceita `1..67108864` |
| `GATEWAY_MAX_TEXT_CHARS` | `16000` | não | Máximo de caracteres (runas) por texto |
| `GATEWAY_MAX_BULK_ITEMS` | `50` | não | Máximo de mensagens por lote |
| `GATEWAY_RATE_PER_MINUTE` | `240` | não | Limite global **e** por API key, em janela fixa de 1 minuto |
| `GATEWAY_SEND_TIMEOUT` | `20s` | não | Timeout de envio/consulta; faixa `1s..60s` |
| `GATEWAY_MEDIA_TIMEOUT` | `45s` | não | Timeout de download/upload de mídia |
| `GATEWAY_ALLOW_HTTP_MEDIA` | `false` | não | Só para testes locais: libera mídia por `http://` (sem TLS) |

Variáveis avançadas (não aparecem no `.env.example`, mas existem no código): `GATEWAY_WHATSAPP_DB`
(padrão `$GATEWAY_DATA_DIR/whatsmeow.db`) e `GATEWAY_DB` (padrão `$GATEWAY_DATA_DIR/gateway.db`).

Validações de boot que **derrubam o processo** (falha rápida, por design):

- `GATEWAY_API_KEYS` vazia ou alguma chave com menos de 16 caracteres;
- `GATEWAY_PUBLIC_BASE_URL` inválida, se definida;
- `GATEWAY_WEBHOOK_URL` inválida ou sem `GATEWAY_WEBHOOK_SECRET`;
- `GATEWAY_WEBHOOK_HEADERS` com entrada sem `Nome=Valor` (ou valor vazio), nome de header fora da
  gramática HTTP ou tentativa de sobrescrever um header interno de entrega;
- `GATEWAY_WEBHOOK_EVENTS` com um tipo desconhecido (os aceitos são `message.received`,
  `message.receipt` e `connection.updated`);
- `GATEWAY_MAX_MEDIA_BYTES` fora de `1..67108864`;
- `GATEWAY_SEND_TIMEOUT` fora de `1s..60s`.

A versão exibida em `/api/v1/status` e em `/healthz` vem do build
(`-ldflags "-X main.version=<tag>"`), não de variável de ambiente.

---

## API HTTP

### Autenticação

As rotas privadas exigem **`X-API-Key: <chave>`** ou **`Authorization: Bearer <chave>`**.
A comparação é feita em **tempo constante** (SHA-256 + `subtle.ConstantTimeCompare`) contra todas
as chaves configuradas. Sem chave válida: `401` com `WWW-Authenticate: Bearer realm="woorkspace-whatsapp"`.

São **públicas** (sem API key): `/healthz`, `/readyz`, `/openapi.yaml`, `/api/v1/openapi.yaml`,
`/` e `/ui/*`. O painel é apenas HTML/JS; ele só funciona depois que você informa a API key
(guardada no `localStorage` do navegador).

### Formatos

Sucesso — sempre envelope `data`:

```json
{ "data": { "id": "3EB0...", "status": "sent" } }
```

Erro — envelope `error` com código estável, mensagem e `request_id`:

```json
{
  "error": {
    "code": "WHATSAPP_NOT_CONNECTED",
    "message": "sessão do WhatsApp desconectada; o gateway vai reconectar automaticamente.",
    "details": { "kind": "not_connected", "retryable": true },
    "request_id": "req_1a2b3c4d5e6f7788"
  }
}
```

O `X-Request-ID` enviado pelo cliente (até 64 caracteres) é reaproveitado; caso contrário o
gateway gera `req_...`. Ele aparece no header da resposta, no corpo de erro e nos logs.

| Código | HTTP típico | Quando |
| --- | --- | --- |
| `VALIDATION` | 400 / 422 | JSON inválido, campo desconhecido (400), telefone/texto/tipo inválido (422) |
| `UNAUTHORIZED` | 401 | API key ausente ou inválida |
| `NOT_FOUND` | 404 | Mensagem inexistente |
| `WHATSAPP_NOT_PAIRED` | 409 | Nenhuma sessão pareada ainda |
| `CONFLICT` | 409 | Webhook de saída desligado (chamada de teste) |
| `RATE_LIMITED` | 429 | Limite local de requisições/minuto estourado (`Retry-After`) |
| `PAYLOAD_TOO_LARGE` | 413 | Mídia/base64 acima do limite |
| `WHATSAPP_NOT_CONNECTED` | 503 | Sessão pareada, mas offline no momento (`retryable: true`) |
| `UPSTREAM_UNAVAILABLE` | 502 | Falha ao baixar/decodificar mídia |
| `INTERNAL` | 500 | Erro inesperado (panic é capturado e logado) |

### Endpoints

13 rotas privadas + rotas públicas de saúde/documentação/painel:

| Método | Rota | Operação no OpenAPI | O que faz |
| --- | --- | --- | --- |
| GET | `/api/v1/status` | `z_get_status` | Estado da sessão, versão, uptime, webhook e contadores |
| GET | `/api/v1/pairing` | `z_get_pairing` | Snapshot do pareamento, incluindo QR em data URL |
| POST | `/api/v1/pairing/start` | `z_start_pairing` | (Re)inicia o fluxo de QR — `202` |
| POST | `/api/v1/pairing/phone` | — | Pareamento por código de 8 dígitos — `200` |
| POST | `/api/v1/pairing/logout` | — | Desconecta o número e permite parear outro — `202` |
| POST | `/api/v1/messages/text` | `send_text` | Envia texto |
| POST | `/api/v1/messages/link` | `send_link` | Envia link com prévia (texto + metadados) |
| POST | `/api/v1/messages/media` | `send_media` | Envia imagem/vídeo/áudio/voice/documento por URL https, `artifact_url`, base64 ou `content` inline (2 MiB); `type` default `document` |
| POST | `/api/v1/messages/bulk` | `send_bulk` | Envia até 50 textos em sequência, com resultado item a item |
| GET | `/api/v1/messages/{id}` | `z_get_message` | Mensagem gravada + recibos de entrega/leitura |
| GET | `/api/v1/contacts/check?phone=` | `check_number` | Verifica se o telefone tem WhatsApp |
| GET | `/api/v1/inbox?since=&limit=` | `list_inbox` | Mensagens recebidas (polling incremental) |
| POST | `/api/v1/webhooks/test` | `z_test_webhook` | Enfileira um evento de teste do webhook — `202` |
| GET | `/healthz` | — | Liveness (público) |
| GET | `/readyz` | — | Readiness: banco acessível + estado do WhatsApp (público) |
| GET | `/openapi.yaml` | — | OpenAPI 3.0.3 embutido (público) |
| GET | `/ui` | — | Painel de pareamento/testes embutido (público; API exige key) |

`/api/v1/pairing/phone` e `/api/v1/pairing/logout` **não** fazem parte do OpenAPI/manifesto: são
operações de operação (feitas pelo `/ui` ou por curl), não ações de automação.

### Exemplos com curl

```bash
KEY="sua-api-key"
BASE="http://localhost:8080"

# Estado e QR
curl -s -H "X-API-Key: $KEY" "$BASE/api/v1/status" | jq
curl -s -H "X-API-Key: $KEY" "$BASE/api/v1/pairing" | jq '.data.qr'

# Texto
curl -s -H "X-API-Key: $KEY" -H 'Content-Type: application/json' \
  -d '{"to":"5511999998888","text":"Olá! Seu boleto vence amanhã."}' \
  "$BASE/api/v1/messages/text" | jq

# Link com prévia
curl -s -H "X-API-Key: $KEY" -H 'Content-Type: application/json' \
  -d '{"to":"5511999998888","url":"https://app.woorkspace.com.br/pagamento/123","text":"Segue o link de pagamento"}' \
  "$BASE/api/v1/messages/link" | jq

# Mídia por URL pública https
curl -s -H "X-API-Key: $KEY" -H 'Content-Type: application/json' \
  -d '{"to":"5511999998888","type":"image","url":"https://exemplo.com/foto.jpg","caption":"Comprovante"}' \
  "$BASE/api/v1/messages/media" | jq

# Lote (máx. 50; intervalo mínimo 50 ms, padrão 300 ms)
curl -s -H "X-API-Key: $KEY" -H 'Content-Type: application/json' \
  -d '{"interval_ms":300,"messages":[{"to":"5511999998888","text":"Lembrete 1"},{"to":"5511888887777","text":"Lembrete 2"}]}' \
  "$BASE/api/v1/messages/bulk" | jq

# Consulta de número
curl -s -H "X-API-Key: $KEY" "$BASE/api/v1/contacts/check?phone=5511999998888" | jq

# Inbox (since aceita RFC3339 ou unix em s/ms)
curl -s -H "X-API-Key: $KEY" "$BASE/api/v1/inbox?limit=20" | jq
```

Regras de destino: aceita telefone com DDI (`5511999998888`), telefone brasileiro sem DDI
(ganha `55` automaticamente), máscaras (`+55 (11) 99999-8888`) ou um JID completo
(`5511...@s.whatsapp.net`, `1203...@g.us`). Campos desconhecidos no JSON são **rejeitados**
(evita typo silencioso na automação).

Imagens decodificáveis (JPEG/PNG/GIF) recebem no servidor uma **miniatura JPEG** (~64 px) e as
dimensões originais no proto, para a prévia aparecer corretamente no aparelho do destinatário.
Formatos que o Go não decodifica (ex.: HEIC/AVIF) seguem sem miniatura, mas a imagem é enviada.

---

## Como parear

O pareamento é feito **uma única vez** por número; a sessão fica persistida no volume em
`GATEWAY_DATA_DIR/whatsmeow.db`.

### Por QR (padrão)

1. Suba o gateway com `GATEWAY_AUTO_PAIR=true` (padrão). Sem sessão, ele já abre o canal de QR.
2. Abra `https://<host>/ui` (ou `http://localhost:8080/ui`).
3. Cole a API key do gateway e clique em **Salvar**.
4. O QR aparece no painel e se renova sozinho a cada ~20 s (a UI consulta o status a cada 2,5 s).
5. No celular: **WhatsApp → Dispositivos conectados → Conectar dispositivo** e escaneie.
6. Confirme em `/api/v1/status`: `state: "connected"`, `logged_in: true`, `phone: "5511..."`.

Se o QR não aparecer, dispare manualmente:

```bash
curl -s -X POST -H "X-API-Key: $KEY" "$BASE/api/v1/pairing/start" | jq
```

### Por código de 8 dígitos (sem câmera)

```bash
curl -s -H "X-API-Key: $KEY" -H 'Content-Type: application/json' \
  -d '{"phone":"5511999998888"}' \
  "$BASE/api/v1/pairing/phone" | jq
# { "data": { "phone": "...", "code": "12AB34CD", "how_to": "...", ... } }
```

No celular: **WhatsApp → Dispositivos conectados → Conectar com número de telefone** e digite o
código. O código expira em poucos minutos; o pareamento por código **substitui** o canal de QR
(não use os dois ao mesmo tempo).

### Logout e troca de número

```bash
# Desconecta o número atual (desvincula o dispositivo)
curl -s -X POST -H "X-API-Key: $KEY" "$BASE/api/v1/pairing/logout" | jq
```

Com `GATEWAY_AUTO_PAIR=true`, o gateway reabre o pareamento alguns segundos depois do logout —
basta escanear o novo QR com o número desejado. Para trocar de número: faça logout, aguarde o
novo QR e pareie o chip novo. O histórico do banco do gateway é preservado, mas a sessão antiga
deixa de existir.

> A sessão fica no volume e **é uma credencial**: quem copiar o volume pode se passar pelo
> dispositivo pareado. Trate backup do `/data` como segredo.

---

## Webhook de saída

Configuração (opcional):

```env
GATEWAY_WEBHOOK_URL=https://api.woorkspace.com.br/hooks/<receiverID>
GATEWAY_WEBHOOK_SECRET=<segredo-forte-compartilhado-com-o-receiver>
GATEWAY_WEBHOOK_HEADERS=X-Woo-Key=whk_...
GATEWAY_WEBHOOK_EVENTS=message.received
```

Se `GATEWAY_WEBHOOK_URL` estiver definida, `GATEWAY_WEBHOOK_SECRET` é **obrigatório** e o boot
falha sem ele. Sem URL, o webhook fica desligado (os eventos não são gravados nem enviados).
`GATEWAY_WEBHOOK_HEADERS` é opcional, mas **necessário** para o receptor de webhooks do
woorkspace (que autentica por `X-Woo-Key`).

`GATEWAY_WEBHOOK_EVENTS` define quais eventos são **entregues automaticamente**. O padrão é
**somente `message.received`**: isso evita que um recibo de entrega/leitura (`message.receipt`)
alimente uma regra que responde a mensagens — cada resposta gera recibo, o recibo vira webhook e
a regra responde de novo (loop). `webhook.test` é sempre entregue, mesmo que não esteja na lista.

| Evento | Quando | Entrega padrão |
| --- | --- | --- |
| `message.received` | Mensagem recebida (texto, mídia, localização, enquete etc.) | **sim** |
| `message.receipt` | Recibo agregado de entrega/leitura (`delivered`, `read`, `played`) | não (opt-in) |
| `connection.updated` | Mudança de estado da conexão (pareado, conectado, desconectado...) | não (opt-in) |
| `webhook.test` | Evento de teste disparado por `POST /api/v1/webhooks/test` | **sempre** |

Recibos só devem ser habilitados (`GATEWAY_WEBHOOK_EVENTS=message.received,message.receipt`) se
houver um **receiver e uma regra separados** que filtrem explicitamente por tipo; nunca habilite
recibos em uma regra que responde mensagens. Na regra de resposta, adicione a condição
`$webhook.type` **eq** `message.received`.

Envelope:

```json
{
  "id": "whe_9f1c...",
  "type": "message.received",
  "occurred_at": "2026-11-29T12:00:00Z",
  "data": { "id": "3EB0...", "chat_jid": "5511...@s.whatsapp.net", "type": "text", "text": "oi" }
}
```

Headers enviados em toda entrega:

| Header | Conteúdo |
| --- | --- |
| `X-Woo-Event` | Tipo do evento (`message.received`, ...) |
| `X-Woo-Delivery` | `whd_` + SHA-256 do corpo (dedupe estável entre reenvios) |
| `X-Woo-Timestamp` | Unix em segundos |
| `X-Woo-Signature` | `sha256=` + HMAC-SHA256 do segredo sobre `<timestamp>.<corpo>` |
| `Content-Type` | `application/json` |
| `User-Agent` | `woorkspace-whatsapp/1.0` |
| `X-Woo-Key` (via `GATEWAY_WEBHOOK_HEADERS`) | Chave do receiver do woorkspace (`whk_...`), quando configurada |
| Outros headers extras | Os pares `Nome=Valor` de `GATEWAY_WEBHOOK_HEADERS`; headers internos não podem ser sobrescritos |

A fila é durável em `app_webhook_outbox` (SQLite): o dispatcher processa a cada 2 s, tenta até
**8 vezes** com backoff de **5 s → 20 min** e descarta o evento depois disso (deixando o erro no
log e no banco). Entregas concluídas são purgadas após 7 dias.

**Fluxo direto para o woorkspace (sem relay):** o receptor de entrada do woorkspace autentica
chamadas pelo header `X-Woo-Key`. Configure
`GATEWAY_WEBHOOK_HEADERS=X-Woo-Key=whk_...` com a **chave bruta exibida uma única vez** na criação
do receiver; a partir daí o gateway entrega direto em `POST /hooks/{receiverID}` com
`X-Woo-Key` + `X-Woo-Signature` + `X-Woo-Delivery`, e o receptor deduplica por `X-Woo-Delivery`.
A assinatura HMAC é uma camada extra para receptores que a validem (o receptor do woorkspace
autentica pela `X-Woo-Key`). `list_inbox` continua disponível como alternativa de polling (útil
quando não se quer expor um receiver).

Headers internos (`Content-Type`, `User-Agent`, `Host`, `Content-Length`, `Connection`,
`Transfer-Encoding`, `X-Woo-Signature`, `X-Woo-Timestamp`, `X-Woo-Event`, `X-Woo-Delivery`) são
reservados: se `GATEWAY_WEBHOOK_HEADERS` tentar sobrescrevê-los, o boot falha com mensagem clara
(assim como formato inválido ou nome de header inválido).

Passo a passo, contrato do receiver e validação de assinatura:
[Integração com o woorkspace](docs/INTEGRACAO-WOORKSPACE.md#webhook-de-entrada).

---

## Integração com o woorkspace

O woorkspace importa este gateway como uma integração `integration/v1`:

- **OpenAPI** servido em `https://<host>/openapi.yaml` (ou arquivo
  [`internal/api/openapi.yaml`](internal/api/openapi.yaml));
- **Manifesto pronto** em [`integrations/woorkspace-integration.json`](integrations/woorkspace-integration.json)
  (11 operações, auth `api_key` no header `X-API-Key`, segredo `WHATSAPP_API_KEY`, timeouts de
  8–15 s e limite de chamadas por operação);
- Os dois formatos foram validados pelo **próprio importador/lint do módulo de Integrações** do
  woorkspace (`make integration-verify` executa esse lint).

O **brief do Copilot** do woorkspace recebe no máximo **6 operações por integração**, ordenadas por
`op_id`, e **não avisa quando trunca** (`briefOperationLimit` em
`internal/modules/assistant/tools/brief.go` do woorkspace-backend). Por isso as 5 operações
administrativas têm prefixo `z_` e ordenam depois das 6 operações úteis de automação:

```text
check_number, list_inbox, send_bulk, send_link, send_media, send_text,
z_get_message, z_get_pairing, z_start_pairing, z_get_status, z_test_webhook
```

As rotas HTTP e os labels **não mudaram** — apenas os `operationId`/IDs da integração. As 6
primeiras são exatamente o conjunto que o Copilot precisa ver, inclusive envio de arquivo
(`send_media`, que aceita `artifact_url` como alias de `url`, `content` inline de até 2 MiB e tem
`type` opcional com default `document`). Quando o contrato mudar, use **Sincronizar OpenAPI** na
integração existente — não é preciso criar outra nem mudar o `integration_id`; depois inicie uma
**nova conversa** com o Copilot. Detalhes:
[INTEGRAÇÃO › Sincronizar o contrato](docs/INTEGRACAO-WOORKSPACE.md#sincronizar-o-contrato-openapi-na-integração-existente).

Fluxo resumido: criar integração → importar OpenAPI (URL ou JSON do manifesto) → conferir as 11
operações → configurar o segredo `WHATSAPP_API_KEY` com a API key do gateway → testar → usar a
ação **“operação de integração”** na automação.

Detalhes, exemplos de payload (lembrete, cobrança, lote) e configuração do webhook receiver:
**[docs/INTEGRACAO-WOORKSPACE.md](docs/INTEGRACAO-WOORKSPACE.md)**.

---

## Deploy

Produção: **Dokploy** na VPS `13.140.236.19`, painel `http://13.140.236.19:3000`, projeto
separado, serviço `woorkspace-whatsapp`, build do `Dockerfile` a partir do repositório
`https://github.com/jmjp/woorkspace-whatsapp` e volume persistente em `/data`.

Domínio atual planejado: **`https://whatsapp.13.140.236.19.sslip.io`** (`sslip.io` resolve para
o IP; HTTPS com certificado Let's Encrypt emitido pelo Traefik). Quando houver DNS em
`woorkspace.com.br`, troque por um subdomínio real e atualize OpenAPI/manifesto.

O deploy pode ser automatizado por [`ops/dokploy/deploy.py`](ops/dokploy/deploy.py) com as
variáveis `DOKPLOY_URL`, `DOKPLOY_EMAIL` e `DOKPLOY_PASS`.

Passo a passo completo (criar app, env, volume, domínio/HTTPS, deploy, verificação, atualização,
rollback, backup e troubleshooting): **[docs/DEPLOY.md](docs/DEPLOY.md)**.

---

## Comandos

| Comando | O que faz |
| --- | --- |
| `make build` | Compila `bin/whatsapp-gateway` com `-trimpath` e versão via ldflags |
| `make test` | `go test ./...` |
| `make vet` | `go vet ./...` |
| `make fmt` | `go fmt ./...` |
| `make run` | Roda localmente com o ambiente atual (`go run ./cmd/whatsapp-gateway`) |
| `make tidy` | `go mod tidy` |
| `make docker-build` | Build da imagem `linux/amd64` (`woorkspace-whatsapp:<VERSION>`) |
| `make compose-up` | `docker compose up -d --build` |
| `make integration-verify` | Roda o lint/importador real do woorkspace contra OpenAPI + manifesto + amostras (precisa do checkout `../wkspace/woorkspace-backend`; ajuste `WOORKSPACE=`) |
| `make clean` | Remove `bin/` e `coverage.out` |

`make integration-verify` copia [`ops/woorkspace-lint/main.go.txt`](ops/woorkspace-lint/main.go.txt)
para dentro do `woorkspace-backend` (como `tools/openapi-check/main.go`), executa o
importador/lint do módulo e valida também as amostras de
[`ops/samples.json`](ops/samples.json) contra os schemas `output`. O verificador e suas opções
estão descritos no cabeçalho desse arquivo e no próprio `Makefile`; a pasta
[`ops/woorkspace-lint`](ops/woorkspace-lint) não faz parte do binário do gateway (a extensão
`.txt` evita que o `go vet ./...`/`go test ./...` tente compilá-la fora do módulo do woorkspace).

---

## Estrutura de pastas

```
woorkspace-whatsapp/
├── cmd/whatsapp-gateway/     # main: bootstrap, sinais, HTTP, fiação dos componentes
├── internal/
│   ├── api/                  # rotas, auth, rate limit, envelopes JSON, OpenAPI e UI embutidos
│   │   └── webui/index.html  # painel de pareamento/testes
│   ├── config/               # leitura e validação das variáveis de ambiente
│   ├── logging/              # slog com saída JSON (capturada pelo Dokploy)
│   ├── store/                # SQLite do gateway: mensagens, recibos, outbox, KV
│   ├── wa/                   # whatsmeow: sessão, pareamento, envio, mídia, tradução de eventos
│   └── webhook/              # fila durável, HMAC, backoff e entrega para o woorkspace
├── integrations/             # manifesto integration/v1 importável pelo woorkspace
├── ops/
│   ├── dokploy/              # automação de deploy no Dokploy
│   ├── woorkspace-lint/      # verificador (main.go.txt) que roda o lint do módulo de Integrações
│   ├── build_integration_manifest.py
│   └── samples.json
├── docs/                     # DEPLOY, INTEGRACAO-WOORKSPACE, OPERACAO
├── Dockerfile                # build multi-stage, binário estático, non-root, /data
├── compose.yaml              # execução manual equivalente ao Dokploy
├── .github/workflows/ci.yml  # CI: vet, testes, gofmt e build da imagem
├── Makefile
├── .env.example
└── README.md
```

---

## Segurança e limitações

**API não oficial e termos de uso**

- O whatsmeow **não é** a API oficial do WhatsApp. O uso está sujeito aos Termos de Serviço e
  pode resultar em **banimento do número**, mesmo com volume baixo.
- Recomendações para a fase de testes: **chip dedicado** (novo, não o número principal), uso
  moderado, mensagens esperadas pelo destinatário (opt-in), sem spam, sem listas compradas.
- Respeite opt-out: se alguém pedir para parar, pare de enviar.

**Chaves e segredos**

- A API key é comparada em tempo constante e pode haver várias simultâneas (rotação sem
  downtime lógico: coloque a nova, atualize consumidores, remova a antiga).
- Se a API key vazar, **rotacione imediatamente** e atualize o segredo `WHATSAPP_API_KEY` no
  woorkspace ([procedimento](docs/OPERACAO.md#6-rotação-de-segredos)).
- O volume `/data` contém a **credencial de sessão do WhatsApp**; backup deve ser cifrado e
  com acesso restrito. Não versione `.env` nem bancos.
- O webhook é assinado com HMAC-SHA256; em receptores próprios, valide `X-Woo-Signature` e o
  timestamp. O receptor do woorkspace usa a autenticação por `X-Woo-Key`.
- A chave `X-Woo-Key` do receiver viaja em `GATEWAY_WEBHOOK_HEADERS`: trate-a como segredo
  (aparece no ambiente do serviço e possivelmente em backups/estado de deploy). Se vazar,
  revogue/recrie o receiver e atualize o header.

**Superfície de rede e abuso**

- Toda rota de API exige API key; apenas saúde, OpenAPI e o painel são públicos.
- O container roda como usuário **non-root**; a imagem é Alpine com binário estático (CGO off).
- Mídia por URL é baixada apenas em **https** (por padrão), **sem seguir redirecionamentos** e
  com **bloqueio de IPs internos** (loopback, redes privadas, link-local, multicast e ULA IPv6)
  — trava de SSRF. `GATEWAY_ALLOW_HTTP_MEDIA` só deve existir em teste local.
- Limites de payload, texto, lote e requisições por minuto contêm clientes descontrolados e
  reduzem o risco de ban.
- Não há download/armazenamento de mídia **recebida**: o gateway guarda apenas metadados
  (tipo, MIME, nome, tamanho) e o texto/legenda.

**Limitações funcionais**

- **Webhook e loop de respostas:** o filtro padrão entrega apenas `message.received`; habilitar
  `message.receipt` sem filtrar `$webhook.type` na regra causa loop resposta → recibo → webhook →
  resposta. O gateway também ignora ecos da própria conta (self-chat/endereço alternativo LID),
  mas isso **não substitui** a condição `$webhook.type eq message.received` na regra. Runbook:
  [OPERAÇÃO › Loop de respostas](docs/OPERACAO.md#76-loop-de-respostas-mensagens-em-rajada).
- Não é uma API com SLA; depende da estabilidade do protocolo do WhatsApp Web.
- Recibos podem chegar agregados e fora de ordem; o status só promove
  `sent → delivered → read`, nunca regride.
- Envios não têm garantia de idempotência fim a fim: se um timeout ocorrer depois de o WhatsApp
  aceitar, o consumidor pode ver a mensagem duplicada. Deduplicate pelo `id` retornado quando
  possível.
- A sessão deve ser usada por **uma única instância** do gateway; duas instâncias com o mesmo
  volume causam `StreamReplaced` e desconexão.
- `/readyz` verifica o banco e mostra o estado do WhatsApp, mas **não** reprova por sessão
  desconectada — monitore `/api/v1/status` para isso.

---

## Documentação

- [README.md](README.md) — este arquivo (visão geral, API, quickstart)
- [docs/DEPLOY.md](docs/DEPLOY.md) — deploy no Dokploy, domínio/HTTPS, volume, rollback e backup
- [docs/INTEGRACAO-WOORKSPACE.md](docs/INTEGRACAO-WOORKSPACE.md) — importar OpenAPI/manifesto,
  configurar segredo, automação, webhook receiver e assinatura
- [docs/OPERACAO.md](docs/OPERACAO.md) — pareamento, monitoramento, logs, limites, backups,
  rotação de segredos e runbook de incidentes
- [integrations/README.md](integrations/README.md) — manifesto `integration/v1` e verificação

**Estado do projeto:** em fase de testes do módulo de Integrações do woorkspace. Não usar como
canal crítico sem acompanhamento humano e sem plano B (API oficial ou outro provedor).
