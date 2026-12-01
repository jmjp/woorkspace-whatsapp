# Operação e runbook

Guia do dia a dia do `woorkspace-whatsapp`: pareamento, monitoramento, limites, fila de webhook,
backups, rotação de segredos e o que fazer nos incidentes mais comuns.

Para instalar/atualizar o serviço, veja [DEPLOY.md](DEPLOY.md). Para importar/configurar a
integração no woorkspace, veja [INTEGRACAO-WOORKSPACE.md](INTEGRACAO-WOORKSPACE.md).

Convenções usadas abaixo:

```bash
BASE="https://whatsapp.13.140.236.19.sslip.io"
KEY="<uma-chave-de-GATEWAY_API_KEYS>"
```

---

## 1. Estado e sinais vitais

O gateway expõe três visões diferentes — não confunda:

| Sinal | O que significa | O que **não** significa |
| --- | --- | --- |
| `GET /healthz` | processo HTTP vivo (usado pelo healthcheck do Docker) | que o WhatsApp está pareado/conectado |
| `GET /readyz` | banco SQLite acessível (`ping`); mostra o estado do WhatsApp | que o WhatsApp está conectado; ele retorna `200` mesmo desconectado |
| `GET /api/v1/status` | visão completa: versão, uptime, webhook, contadores e snapshot da sessão | disponibilidade do WhatsApp em si |

```bash
curl -sS "$BASE/healthz" | jq
curl -sS "$BASE/readyz" | jq
curl -sS -H "X-API-Key: $KEY" "$BASE/api/v1/status" | jq \
  '{gateway, whatsapp: {state: .whatsapp.state, connected: .whatsapp.connected, logged_in: .whatsapp.logged_in, phone: .whatsapp.phone, last_error: .whatsapp.last_error}, counters}'
```

Estados possíveis de `whatsapp.state`:

| Estado | Significado | Esperado em operação normal |
| --- | --- | --- |
| `starting` | processo iniciando | só nos primeiros segundos |
| `pairing` | aguardando leitura do QR/código | só no primeiro pareamento ou após logout |
| `connected` | sessão ativa e conexão aberta | estado normal |
| `disconnected` | pareado, mas offline/reconectando | transitório; alarme se durar minutos |
| `logged_out` | sessão encerrada (pelo celular ou por `/pairing/logout`) | exige novo pareamento |

Campos úteis do snapshot: `connected`, `logged_in`, `phone`, `push_name`, `connected_at`,
`last_error`, `updated_at`, `qr` (quando em pareamento).

### Contadores

`counters` em `/api/v1/status`:

- `inbound` — mensagens recebidas gravadas;
- `outbound` — mensagens enviadas gravadas;
- `webhooks_pending` — entregas pendentes na fila do webhook (não entregues).

Um `webhooks_pending` que só cresce é sinal de receptor fora do ar, URL/segredo errado ou
`X-Woo-Key` ausente/errada em `GATEWAY_WEBHOOK_HEADERS`.

---

## 2. Pareamento e sessão

O pareamento acontece **uma vez por número**. A sessão fica em `GATEWAY_DATA_DIR/whatsmeow.db`
(volume `/data`) e sobrevive a deploys e restarts.

### 2.1 Primeiro pareamento (QR)

1. Abra `$BASE/ui` no navegador.
2. Cole a API key do gateway e clique em **Salvar** (ela fica no `localStorage` deste navegador).
3. Com `GATEWAY_AUTO_PAIR=true` e sem sessão, o QR aparece sozinho. Se não aparecer, clique em
   **Gerar novo QR** (ou `POST /api/v1/pairing/start`).
4. No celular: **WhatsApp → Dispositivos conectados → Conectar dispositivo** e escaneie.
5. O QR se renova a cada ~20 s (a UI consulta o status a cada 2,5 s). Escaneie o QR **atual**.
6. Confirme em `/api/v1/status`: `state: "connected"`, `logged_in: true`, `phone` preenchido.

O QR é devolvido como data URL (`qr.png_data_url`) apenas para chamadas autenticadas — a API key
é o que protege o pareamento. **Não compartilhe a API key**: com ela é possível, por exemplo,
iniciar pareamento quando não há sessão.

### 2.2 Pareamento por código de 8 dígitos (sem câmera)

```bash
curl -s -H "X-API-Key: $KEY" -H 'Content-Type: application/json' \
  -d '{"phone":"5511999998888"}' "$BASE/api/v1/pairing/phone" | jq
```

No celular: **WhatsApp → Dispositivos conectados → Conectar com número de telefone** e digite o
código. Observações:

- o código expira em poucos minutos;
- o pareamento por código **cancela o canal de QR** (não use os dois ao mesmo tempo);
- se a sessão já existir, a chamada retorna `422 VALIDATION` (“sessão já pareada; faça logout para
  parear outro número”);
- o telefone aceita as mesmas regras de normalização dos envios (DDI/DDD).

### 2.3 Logout × desconectar temporariamente

`POST /api/v1/pairing/logout` é **destrutivo**: ele desvincula o dispositivo no WhatsApp
(`client.Logout`) e, com `GATEWAY_AUTO_PAIR=true`, o gateway reabre o pareamento alguns segundos
depois.

```bash
curl -s -X POST -H "X-API-Key: $KEY" "$BASE/api/v1/pairing/logout" | jq
# { "data": { "logged_out": true } }
```

- Use logout quando quiser **trocar de número** ou quando a sessão precisa ser revogada;
- **não** use logout para “reiniciar o serviço”: reinicie o container/deploy; a sessão é preservada;
- após logout, envios retornam `409 WHATSAPP_NOT_PAIRED` até um novo pareamento;
- a UI pede confirmação antes de desconectar.

### 2.4 Troca de número

1. Comunique quem usa a integração que o número emissor vai mudar (o destinatário verá outro
   remetente).
2. Faça `POST /api/v1/pairing/logout` (ou o botão da UI).
3. Aguarde o novo QR (AutoPair) e pareie o **chip novo**.
4. Confirme `phone`/`state` no `/api/v1/status` e faça um envio de teste.
5. Atualize cadastros/automações que exibam o número antigo.
6. O histórico e a fila do banco do gateway são preservados; a sessão antiga não.

### 2.5 Sinais de sessão degradada

| Sinal | Leitura |
| --- | --- |
| `state: disconnected` por mais de ~2 min | reconexão automática está tentando; veja logs |
| `last_error` com “outra instância conectou com a mesma sessão” | `StreamReplaced`: há dois containers usando o mesmo volume |
| `state: logged_out` inesperado | alguém removeu o dispositivo no celular (ou o WhatsApp revogou) |
| `logged_in: true` mas `connected: false` | sessão válida, conexão caindo; aguarde watchdog |
| QR não aparece em `pairing` | canal de QR não abriu; reinicie o pareamento e veja os logs |

---

## 3. Monitoramento

### 3.1 O que monitorar

| Métrica/sinal | Como obter | Alerta sugerido |
| --- | --- | --- |
| Processo vivo | `GET /healthz` (200) | 2 falhas consecutivas |
| Banco disponível | `GET /readyz` (200) | 2 falhas consecutivas |
| Sessão conectada | `/api/v1/status` → `whatsapp.connected` | `false` por > 5 min |
| Sessão pareada | `whatsapp.logged_in` | `false` (exige pareamento) |
| Fila de webhook | `counters.webhooks_pending` | crescendo por > 10 min ou > 100 |
| Rajada de envios | `counters.outbound` (delta entre leituras) | crescimento anormal (possível loop de respostas) |
| `message.receipt` em excesso | logs de webhook por evento | volume muito acima do normal |
| Erros HTTP 5xx | logs JSON (`status >= 500`) | qualquer taxa sustentada |
| 401/403 | logs | pico (segredo errado/rotação incompleta) |
| 429 | logs | pico (automação agressiva) |
| Espaço em disco | host/VPS | > 80% |
| Backup do volume | rotina externa | atraso > 24 h |

Não há endpoint de métricas Prometheus. Para uma primeira camada, use um monitor externo
(Uptime Kuma, Better Stack etc.) batendo em `/healthz` e `/readyz`, e uma checagem autenticada
periódica em `/api/v1/status` para `connected`/`webhooks_pending`.

### 3.2 Painel `/ui`

O painel é uma ferramenta de operação e teste:

- atualiza o status a cada 2,5 s e o inbox a cada 15 s;
- mostra estado, número, nome, conectado em, contadores e fila do webhook;
- permite gerar QR, parear por código, desconectar, enviar texto, enviar mídia por URL, testar
  webhook e consultar número.

O painel é público (HTML/JS), mas todas as chamadas de API exigem a API key. Em máquina
compartilhada, não deixe a chave salva no navegador.

### 3.3 Logs

Os logs são **JSON em uma linha**, no `stdout`, capturados pelo Dokploy. O nível vem de
`GATEWAY_LOG_LEVEL` (`info` padrão; `debug` para investigar).

Exemplo de log de requisição HTTP:

```json
{"time":"2026-11-29T12:00:01.123456789Z","level":"INFO","msg":"http","method":"POST","path":"/api/v1/messages/text","status":200,"bytes":131,"duration_ms":42,"request_id":"req_1a2b3c4d5e6f7788","remote":"203.0.113.10"}
```

Outros eventos relevantes:

| `msg` | Significado |
| --- | --- |
| `iniciando whatsapp-gateway` | boot, com `version` e `addr` |
| `HTTP pronto` | servidor escutando |
| `estado do WhatsApp` | mudança de estado (`state`) |
| `mensagem recebida` | inbound (`id`, `chat`, `type`, `group`) |
| `evento enfileirado para o webhook` | evento na fila (`event`, `id`, `bytes`) |
| `webhook entregue` / `webhook falhou; reagendado` | resultado da entrega e `attempts`/`in` |
| `webhook descartado após 8 tentativas` | evento perdido (fila esgotou retentativas) |
| `WhatsApp conectado` / `WhatsApp desconectado; tentando reconectar` | ciclo de conexão |
| `sessão encerrada no celular (logout)` | sessão revogada |
| `panic no handler HTTP` | bug; inclui `path`/`request_id` |

Consultas úteis (se os logs estiverem em um arquivo/stream):

```bash
# últimos erros
docker logs --since 1h <container> 2>&1 | jq -c 'select(.level=="ERROR")'

# acompanhar um request pelo id devolvido no header/erro
docker logs --since 2h <container> 2>&1 | jq -c 'select(.request_id=="req_...")'

# entregas de webhook com problema
docker logs --since 6h <container> 2>&1 | jq -c 'select(.msg|startswith("webhook"))'
```

O log de HTTP inclui `remote` (primeiro IP de `X-Forwarded-For`, quando presente) e é omitido para
`/healthz` para não poluir. **Atenção a PII:** os logs podem conter números de telefone/JIDs em
mensagens de erro e eventos; restrinja o acesso e a retenção.

---

## 4. Limites e fila

### 4.1 Limites aplicados

| Recurso | Limite padrão | Como ajustar |
| --- | --- | --- |
| Mídia (arquivo) | 16 MiB | `GATEWAY_MAX_MEDIA_BYTES` (1..64 MiB) |
| Base64 de mídia | 3 MiB de string | constante `maxBase64MediaBytes` (código) |
| Conteúdo inline (`content`) | 2 MiB | handler `sendMedia` (código; acima responde `413 PAYLOAD_TOO_LARGE`) |
| Corpo do JSON de mídia | 4 MiB | handler `sendMedia` (código) |
| Texto | 16.000 caracteres (runas) | `GATEWAY_MAX_TEXT_CHARS` |
| Lote | 50 mensagens | `GATEWAY_MAX_BULK_ITEMS` |
| Intervalo do lote | padrão 300 ms, mínimo 50 ms | `interval_ms` na chamada |
| Requisições | 240/min **global** e **por API key** | `GATEWAY_RATE_PER_MINUTE` |
| Timeout de envio/consulta | 20 s (1..60 s) | `GATEWAY_SEND_TIMEOUT` |
| Timeout de mídia | 45 s | `GATEWAY_MEDIA_TIMEOUT` |
| Consulta de números | 20 telefones por chamada | código |
| Inbox | 1..500 (fora da faixa cai em 100) | parâmetro `limit` |
| Tentativas de webhook | 8 | código (dispatcher) |

O rate limit é uma **janela fixa de 1 minuto**, em memória, por instância: reiniciar zera os
contadores. Rotas públicas (`/healthz`, `/readyz`, `/openapi.yaml`, `/ui`) não consomem cota. O
painel aberto consome cota (polling de 2,5 s ≈ 24 req/min) — relevante se você baixar
`GATEWAY_RATE_PER_MINUTE`.

Além do limite do gateway, o **manifesto** da integração impõe `rate_limit_per_min` por operação
(ex.: `send_bulk` 6/min, `send_media` 20/min, `send_text` 60/min) no runner do woorkspace. Esses
limites são independentes: o runner pode recusar uma chamada antes mesmo de ela chegar ao
gateway. Se a automação precisar de mais vazão, ajuste o manifesto/runner **e** avalie o limite do
gateway e o risco de ban do WhatsApp.

### 4.2 Fila do webhook

- Local: tabela `app_webhook_outbox` em `gateway.db`;
- Processamento: a cada 2 s, até 20 pendências por ciclo;
- Timeout por entrega: 10 s;
- Retentativa: até **8 tentativas**, backoff 5 s, 15 s, 45 s, ~2 min, ~7 min, 20 min, 20 min;
- Depois de 8 tentativas o evento é marcado como entregue (descartado) e o erro fica em
  `last_error`/log;
- Entregas concluídas são purgadas após 7 dias (tarefa a cada 30 min);
- `counters.webhooks_pending` mostra quantos itens não foram entregues.

Inspeção da fila (requer acesso ao SQLite; o container não traz `sqlite3`, então copie o banco ou
use a imagem Alpine com o pacote):

```bash
# Exemplo: inspecionar uma cópia do banco (não escreva no banco de produção;
# prefira parar o serviço ou usar o backup online do SQLite para uma cópia consistente)
docker cp <container>:/data/gateway.db /tmp/gateway.db
sqlite3 /tmp/gateway.db \
  "SELECT id, event, attempts, datetime(next_at/1000,'unixepoch'), last_error
     FROM app_webhook_outbox WHERE delivered_at IS NULL ORDER BY next_at LIMIT 20;"
```

Regras práticas:

- evento descartado após 8 tentativas **não é reenfileirado automaticamente**; para recuperar o
  conteúdo, use `list_inbox`/`z_get_message` do período ou gere um novo evento a partir da origem;
- não edite a fila manualmente em produção sem parar o gateway; fluxos concorrentes podem perder
  ou duplicar entregas;
- se o receptor ficou fora por muito tempo, pode haver perda após ~50 min de retentativas — monitore
  `webhooks_pending` e o log de descarte.

### 4.3 Tempo de resposta

- Texto/link: normalmente < 1 s; limite de 20 s por envio (`GATEWAY_SEND_TIMEOUT`);
- Mídia: download + upload com limite de 45 s (`GATEWAY_MEDIA_TIMEOUT`);
- Lote: `n × (envio + interval_ms)`; com 50 mensagens e 300 ms, espere dezenas de segundos. O
  servidor HTTP tem `WriteTimeout` de 90 s e a integração do woorkspace usa timeouts de **8–15 s
  por operação** (`send_media`/`send_bulk` = 15 s) — lotes grandes podem estourar o timeout do
  runner mesmo que o gateway continue processando; prefira lotes menores (ex.: 10–20) para
  automação interativa.

---

## 5. Backups e restauração

O volume `/data` contém:

| Arquivo | Conteúdo |
| --- | --- |
| `whatsmeow.db` (+ `-wal`/`-shm`) | sessão/credenciais do WhatsApp (sensível) |
| `gateway.db` (+ `-wal`/`-shm`) | histórico de mensagens, recibos, fila de webhook, KV |

Rotina recomendada:

- **Diário:** snapshot do volume com o serviço parado (ou `.backup` do SQLite) + cópia cifrada
  fora da VPS;
- **Antes de:** deploy grande, troca de número, alteração de esquema/integração;
- **Retenção:** 7 diários + 4 semanais (ajuste à política);
- **Teste de restauração:** mensal, em ambiente separado;
- **Segredos:** backup separado das variáveis de ambiente e da API key (não ficam no volume).

Procedimentos completos de backup/restauração (comandos Docker, backup a quente, cuidados com
WAL e sessão): [DEPLOY.md › Backup do volume](DEPLOY.md#backup-do-volume).

Regras de ouro:

1. Backup do `/data` **é segredo** (permite se passar pelo dispositivo pareado).
2. Não restaure um backup antigo por cima de uma sessão nova sem decidir qual número vale.
3. Se o celular removeu o dispositivo, nenhum backup “antigo” resolve por si: pode ser preciso
   parear de novo.
4. Faça backup antes de trocar de número — o histórico é preservado, mas a sessão não.

---

## 6. Rotação de segredos

### 6.1 API key do gateway

O gateway aceita **várias chaves** separadas por vírgula, o que permite rotação sem quebra:

1. Gere a nova chave: `openssl rand -hex 24`.
2. No gateway: `GATEWAY_API_KEYS=<nova>,<antiga>` e **deploy** (reinício necessário; a sessão do
   WhatsApp é preservada).
3. No woorkspace: atualize o segredo `WHATSAPP_API_KEY` da integração para a nova chave.
4. Valide `z_get_status` e um envio de teste.
5. Remova a chave antiga: `GATEWAY_API_KEYS=<nova>` e **deploy**.
6. Procure nos logs por `401` de consumidores que ainda usavam a chave antiga.

Se a chave **vazou**, não espere: coloque uma chave nova sozinha, faça deploy, atualize o
woorkspace imediatamente e revogue a antiga. Lembre que a chave também dá acesso ao pareamento
quando não há sessão.

### 6.2 Segredo do webhook (`GATEWAY_WEBHOOK_SECRET`)

O gateway assina com **um** segredo; o receptor precisa aceitar exatamente esse segredo. Sequência
segura:

1. Configure o **receptor** para aceitar o novo segredo (idealmente aceitando os dois
   temporariamente, se for possível).
2. Atualize `GATEWAY_WEBHOOK_SECRET` no gateway e faça deploy.
3. Confirme `webhooks_pending` voltando a zero e `webhook.test` recebido/validado.
4. Remova o segredo antigo do receptor.

A rotação da chave `X-Woo-Key` do receiver é separada (veja §6.4). Observação: o receptor de
webhooks do woorkspace autentica pela `X-Woo-Key`; a assinatura HMAC é uma camada extra que
receptores próprios podem validar. Se o seu receptor não valida `X-Woo-Signature`, girar
`GATEWAY_WEBHOOK_SECRET` não muda a autenticação dele — o que importa é a `X-Woo-Key`.

Se o receptor só aceitar um segredo por vez, faça a troca em janela curta: entregas que falharem
durante a transição ficam na fila e são **reassinadas com o segredo vigente** na próxima
tentativa (até 8), então a fila tende a se recuperar depois que os dois lados convergirem.

### 6.3 Credencial de sessão do WhatsApp

Não há “rotação” de sessão: a credencial vive em `whatsmeow.db`. Se o volume vazar ou o
dispositivo for comprometido:

1. No celular, remova o dispositivo em **Dispositivos conectados** (ou faça logout no gateway);
2. Rode `POST /api/v1/pairing/logout`;
3. Pareie novamente e descarte o backup antigo do volume;
4. Se possível, troque o chip/número.

### 6.4 Rotação do segredo do receiver do woorkspace

O receiver do woorkspace tem a própria chave `X-Woo-Key` (gerada na criação, exibida uma única vez
e não recuperável). O gateway a envia via `GATEWAY_WEBHOOK_HEADERS=X-Woo-Key=whk_...`.

Procedimento:

1. Recrie o receiver no woorkspace e copie a nova `whk_...`.
2. Atualize `GATEWAY_WEBHOOK_HEADERS` (ou `WOORKSPACE_WHATSAPP_WEBHOOK_KEY`/
   `webhook_key` no estado) e reaplique o ambiente (`deploy.py env`) + deploy.
3. Valide com `POST /api/v1/webhooks/test` e confira o receipt.
4. Revogue o receiver antigo, se aplicável.

Se você trocar apenas a chave e não o segredo HMAC, não é preciso mexer em
`GATEWAY_WEBHOOK_SECRET`. Veja
[INTEGRAÇÃO › Webhook de entrada](INTEGRACAO-WOORKSPACE.md#webhook-de-entrada).

---

## 7. Incidentes comuns

### 7.1 QR expirado / QR não aparece

**Sintomas:** `state: "pairing"`, página `/ui` sem QR ou QR que muda antes de escanear; após o
tempo, envios continuam `409 WHATSAPP_NOT_PAIRED`.

**O que verificar:**

1. `GET /api/v1/status` → `state`, `logged_in`, `last_error`, `qr.expires_at`;
2. logs: `estado do WhatsApp`, erro de pareamento, falha ao abrir canal de QR;
3. é o primeiro pareamento? já existe sessão? (com sessão, `start` retorna `422`);
4. relógio do servidor (NTP): horário muito errado pode invalidar o fluxo do WhatsApp;
5. conectividade de saída do container com a internet (o whatsmeow abre WebSocket em 443);
6. limite de dispositivos conectados no celular (remova dispositivos antigos);
7. QR renovando: escaneie o **atual** (a UI atualiza a cada 2,5 s).

**Ações:**

```bash
curl -s -X POST -H "X-API-Key: $KEY" "$BASE/api/v1/pairing/start" | jq
```

Se continuar falhando, reinicie o serviço (deploy/redeploy). Se o banco de sessão estiver
corrompido (logs de erro ao abrir `whatsmeow.db`), restaure um backup ou recomece o pareamento
(atenção: recomeçar perde a sessão, não o histórico do gateway).

### 7.2 `503 WHATSAPP_NOT_CONNECTED`

**Sintomas:** operações de envio retornam `503` com `details.retryable: true`; `/status` mostra
`connected: false` (mas `logged_in: true`).

**Causas prováveis:**

- rede instável ou queda momentânea do WhatsApp Web;
- processo reiniciando (deploy) e ainda reconectando;
- conflito de sessão (`StreamReplaced`) por duas instâncias;
- sessão revogada no celular (aí vira `logged_out`).

**O que verificar:**

1. `/api/v1/status`: `state`, `last_error`, `connected_at`;
2. logs: `WhatsApp desconectado; tentando reconectar`, `outra instância conectou com a mesma
   sessão`, `falha de conexão`;
3. quantas réplicas/containers estão rodando com o mesmo volume;
4. conectividade de saída (DNS/443) e horário do servidor.

**Ações:** aguarde de 1 a 2 minutos (o watchdog tenta reconectar a cada 20 s; o `connectLoop` usa
backoff exponencial de 1 s a 32 s). Se houver duas instâncias, escale para 1. Se persistir por muito tempo,
reinicie o serviço; se `logged_out`, pareie novamente. O runner do woorkspace trata `503` como
retentável, então os envios podem se recuperar sozinhos.

### 7.3 `429 RATE_LIMITED`

**Sintomas:** HTTP `429`, `Retry-After` no header, erro `RATE_LIMITED`; a automação pode disparar
retentativas em cascata.

**O que verificar:**

1. volume de chamadas por minuto (global e por API key) versus `GATEWAY_RATE_PER_MINUTE` (240);
2. o próprio WhatsApp também pode limitar/rejeitar envios agressivos (risco de ban) — 429 local e
   bloqueio do WhatsApp são coisas diferentes;
3. `Retry-After`/`retry_after_s` na resposta;
4. automações em loop, retentativas sem backoff, lote grande com intervalo baixo, painel aberto
   consumindo cota;
5. múltiplas chaves: o limite por chave evita que uma consuma a cota das outras, mas o global
   continua valendo.

**Ações:** respeite o `Retry-After`; reduza volume; aumente intervalo do lote; agrupe lembretes;
não aumente `GATEWAY_RATE_PER_MINUTE` sem avaliar o risco de ban. Se o 429 vier do WhatsApp (envio
falhando de forma repetida), pare a campanha e reduza o ritmo.

### 7.4 `413 PAYLOAD_TOO_LARGE` (mídia grande)

**Sintomas:** `413` com `PAYLOAD_TOO_LARGE`; mensagem citando limite de bytes.

**O que verificar:**

- tamanho real do arquivo (após download) versus `GATEWAY_MAX_MEDIA_BYTES` (16 MiB);
- base64: a string tem limite de 3 MiB (≈ 2,2 MiB de arquivo) e o corpo JSON de mídia tem limite
  de 4 MiB;
- `content` (texto/HTML inline): limite de **2 MiB**; para arquivos maiores ou binários, use `url`;
- o limite do WhatsApp também existe; arquivos muito grandes podem ser recusados.

**Ações:** comprima/reduza a imagem, use PDFs menores, prefira `send_link` para arquivos grandes
ou hospede o arquivo e envie o link. Não aumente o limite no gateway sem checar o limite do
WhatsApp e o timeout de 45 s.

### 7.5 Webhook falhando / fila crescendo

**Sintomas:** logs `webhook falhou; reagendado`; `counters.webhooks_pending` > 0 e crescendo;
depois de ~50 min, `webhook descartado após 8 tentativas`.

**O que verificar:**

1. `POST /api/v1/webhooks/test` retorna `409`? → `GATEWAY_WEBHOOK_URL`/`_SECRET` não configurados
   ou não aplicados no deploy;
2. URL do receptor correta e acessível a partir do container (DNS, TLS, firewall de saída);
3. receptor respondendo `2xx` (o gateway considera falha qualquer não-`2xx`, timeout de 10 s ou
   erro de rede);
4. autenticação do receptor: `X-Woo-Key` correta em `GATEWAY_WEBHOOK_HEADERS` (se o receiver foi
   recriado, a chave mudou);
5. assinatura: `GATEWAY_WEBHOOK_SECRET` igual ao configurado no receptor; timestamp; corpo bruto;
6. dedupe do receptor (`X-Woo-Delivery`) não pode estar rejeitando como duplicata por engano;
7. logs do receptor e do gateway para o mesmo `event`/horário.

**Ações:** corrija URL/segredo/header do receptor e faça deploy; a fila retenta sozinha até 8
vezes. Falhas transitórias (ex.: HTTP `502` do receptor) são esperadas e voltam pela fila — no
incidente, um `webhook.test` falhou duas vezes e foi entregue na 3ª tentativa; confira os logs
`webhook entregue` (com `attempts`). Se os eventos já foram descartados, recupere o conteúdo via
`list_inbox`/`z_get_message` do período ou reprocesse a origem. Alternativa de contingência:
`list_inbox` por polling enquanto o receiver é ajustado.

### 7.6 Loop de respostas (mensagens em rajada)

**Sintomas:** `counters.outbound` em `/api/v1/status` crescendo muito rápido; dezenas/centenas de
eventos `message.receipt` nos logs; sequência de `evento enfileirado para o webhook` e
`webhook entregue`; `webhooks_pending` oscilando/crescendo; o contato afetado recebendo mensagens
repetidas; risco de `429` e de ban do número.

**Causa:** regra no woorkspace com gatilho `webhook_received` que responde **sem condição de
tipo**. O gateway entregava `message.receipt` (e, conforme o filtro, `connection.updated`); cada
resposta enviada pelo gateway gerava recibo, o recibo virava webhook, a regra disparava de novo e
respondia outra vez. Em um incidente real isso produziu ~86 mensagens e 170+ webhooks em poucos
minutos. Ecos da própria conta (self-chat/endereço alternativo LID) também podiam entrar como
mensagem de terceiro; o gateway agora os ignora.

**Correção:**

1. **Desligue/pause a regra no woorkspace imediatamente** (e outras regras de resposta
   semelhantes).
2. Confirme no gateway `GATEWAY_WEBHOOK_EVENTS=message.received` (padrão). Se alguém tiver
   habilitado `message.receipt`, remova e faça deploy.
3. Na regra, adicione a condição `$webhook.type` **eq** `message.received` — mesmo que o filtro
   padrão do gateway já exclua recibos (defesa em profundidade).
4. Se recibos forem realmente necessários, use **receiver e regra separados**, filtrando
   `$webhook.type eq message.receipt`, sem resposta automática em loop.
5. Revise outras automações com gatilho `webhook_received` que respondem mensagens.

> Eventos já enfileirados antes da mudança **não** são removidos pelo filtro: mantenha a regra
> desligada até `webhooks_pending` chegar a zero (ou os retries esgotarem) para não reiniciar o
> ciclo com recibos antigos.

**Diagnóstico:**

```bash
# Contadores: compare o crescimento de outbound em duas leituras seguidas
curl -s -H "X-API-Key: $KEY" "$BASE/api/v1/status" | jq '.data.counters'

# Logs: procure message.receipt em rajada e entregas de webhook
docker logs --since 15m <container> 2>&1 | \
  jq -c 'select(.msg|test("evento enfileirado|webhook entregue|webhook falhou")) | {msg,event,id,attempts}'
```

Também confira no `/api/v1/status` o `whatsapp.state` (o gateway pode continuar conectado durante
o loop) e a configuração de `GATEWAY_WEBHOOK_EVENTS` no ambiente do serviço.

**Depois do incidente:** revise o contato afetado (mensagens repetidas, possível opt-out), pause
campanhas por um período, monitore `429`/`TemporaryBan` e o volume enviado — rajadas aumentam o
risco de banimento do número. Para a prevenção, veja
[INTEGRAÇÃO › Evite loop de respostas](INTEGRACAO-WOORKSPACE.md#3-evite-loop-de-respostas-condição-obrigatória-na-regra).

### 7.7 Sessão substituída (`StreamReplaced`)

**Sintomas:** `last_error` “outra instância conectou com a mesma sessão (stream substituído)”;
desconexões repetidas; envios intermitentes.

**Causa:** dois containers/processos usando o mesmo `/data` (ex.: deploy antigo ainda rodando,
réplica duplicada, teste local apontando para o volume de produção).

**Ação:** garanta **uma única instância**; encerre o container/processo duplicado; se necessário,
pareie novamente. Nunca rode o gateway local com a cópia do `whatsmeow.db` de produção em paralelo.

### 7.8 Container em restart loop

**Sintomas:** healthcheck `unhealthy`, reinícios, logs de erro de configuração.

**O que verificar (a maioria falha no boot por configuração):**

- `GATEWAY_API_KEYS` ausente/curta;
- `GATEWAY_WEBHOOK_URL` sem `GATEWAY_WEBHOOK_SECRET`;
- `GATEWAY_WEBHOOK_HEADERS` inválido (entrada sem `Nome=Valor` ou valor vazio, nome fora da
  gramática HTTP ou tentativa de sobrescrever header interno);
- URL/tempo/limites inválidos;
- volume `/data` sem permissão (usuário non-root do container);
- porta 8080 já em uso (raro no container).

Veja [DEPLOY › container sobe e reinicia](DEPLOY.md#container-sobe-e-reinicia-crashloop).

### 7.9 Mensagens duplicadas

**Causas:** retentativa do runner em `5xx/429/408` após o WhatsApp já ter aceitado; reenvio manual;
duplicata na origem da automação.

**Ações:** deduplique no consumidor pelo `id` retornado/conteúdo; evite retentativas cegas em
`send_*`; use `id` também para conciliar `z_get_message`. O gateway não oferece chave de
idempotência de envio.

### 7.10 Número banido ou temporariamente bloqueado

**Sintomas:** eventos/logs de `TemporaryBan`, envios falhando de forma persistente, sessão
derrubada.

**Ações:**

1. **Pare todas as campanhas** imediatamente.
2. Não tente contornar com mais volume/novos disparos.
3. Verifique o celular (mensagens do WhatsApp sobre violação de termos).
4. Se for temporário, aguarde o prazo informado; se for banimento, o número pode não voltar —
   prepare um chip novo dedicado e reveja opt-in/volume/qualidade da lista.
5. Registre o incidente; banimento é um dos riscos assumidos por usar API não oficial.

### 7.11 Mídia recebida não aparece

**Comportamento esperado:** o gateway **não baixa** mídia recebida; `message.received`/`list_inbox`
trazem apenas metadados (`media_mime`, `media_filename`, `media_size`). Se a automação precisa do
arquivo, isso não é suportado hoje — use outro canal para obtê-lo.

### 7.12 Mensagem de grupo/broadcast ignorada

`is_group: true` é entregue normalmente em `message.received`/`inbox`; broadcasts/stories são
ignorados (`info.Chat.Server == BroadcastServer`). Mensagens enviadas pelo próprio número
(`isFromMe`) não entram como recebidas.

---

## 8. Janela de manutenção e mudanças

- Deploy/reinício derruba a conexão por alguns segundos; evite durante campanhas.
- O desligamento é gracioso (até 10 s para o HTTP terminar); envios em andamento podem falhar.
- A fila de webhooks é persistida e continua depois do restart; o rate limit em memória zera.
- Mudanças de configuração exigem restart/redeploy (não há hot reload).
- Alterações de OpenAPI/manifesto exigem **Sincronizar OpenAPI** na integração do woorkspace (veja
  [INTEGRAÇÃO › Sincronizar o contrato](INTEGRACAO-WOORKSPACE.md#sincronizar-o-contrato-openapi-na-integração-existente)).
- Mudanças de domínio exigem atualizar OpenAPI + manifesto + `GATEWAY_PUBLIC_BASE_URL` e
  **sincronizar o OpenAPI** na integração
  ([DEPLOY › Mudança de domínio](DEPLOY.md#mudança-de-domínio)).

---

## 9. Rotinas recomendadas

### Diário

- [ ] `/healthz` e `/readyz` OK;
- [ ] `/api/v1/status`: `connected: true`, `logged_in: true`;
- [ ] `webhooks_pending` próximo de 0;
- [ ] revisar logs `ERROR`/`WARN` e `webhook descartado`;
- [ ] conferir se o backup do volume rodou.

### Semanal

- [ ] revisar volume de envios, 429 e falhas por número;
- [ ] conferir espaço em disco e retenção de logs;
- [ ] conferir atualizações/deploys pendentes e versão em `/healthz`;
- [ ] validar um envio de ponta a ponta e um `webhook.test` (se configurado);
- [ ] revisar opt-ins/opt-outs e qualidade das listas.

### Mensal

- [ ] testar restauração do backup em ambiente separado;
- [ ] revisar acessos à API key/volume/segredos e rotação se necessário;
- [ ] revisar limites (mídia, texto, lote, rate) frente ao uso real;
- [ ] revisar riscos de ban (volume, reclamações, qualidade do número).

---

## 10. Referência rápida de incidentes

| Código/HTTP | Significado | Primeira ação |
| --- | --- | --- |
| `401 UNAUTHORIZED` | API key ausente/errada | conferir segredo `WHATSAPP_API_KEY` e `GATEWAY_API_KEYS` |
| `409 WHATSAPP_NOT_PAIRED` | sem sessão | parear em `/ui` |
| `409 CONFLICT` | webhook desligado (teste) ou estado inválido | configurar `GATEWAY_WEBHOOK_URL`/`SECRET` |
| `422 VALIDATION` | entrada inválida | corrigir payload/telefone/texto/tipo |
| `413 PAYLOAD_TOO_LARGE` | mídia/base64/`content` grande | reduzir/comprimir, usar `url` ou link |
| `429 RATE_LIMITED` | limite local ou do WhatsApp | respeitar `Retry-After`, reduzir volume |
| `502 UPSTREAM_UNAVAILABLE` | falha ao baixar/decodificar mídia | conferir URL/rede; pode ser retentável |
| `503 WHATSAPP_NOT_CONNECTED` | sessão offline | aguardar reconexão; ver §7.2 |
| `500 INTERNAL` | erro inesperado | logs com `request_id`; abrir incidente |

Sempre que possível, inclua o **`request_id`** (header `X-Request-ID` da resposta ou
`error.request_id`) ao investigar logs — ele conecta a requisição ao evento correspondente.
