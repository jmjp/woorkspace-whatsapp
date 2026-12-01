# Deploy no Dokploy

Este documento cobre o deploy de produção do `woorkspace-whatsapp` no **Dokploy**, na VPS
`13.140.236.19`, incluindo criação do serviço, domínio/HTTPS, volume, verificação, atualização,
rollback, backup e troubleshooting.

O gateway é um **projeto separado** no painel do Dokploy — não faz parte do projeto do monorepo
woorkspace. O serviço se chama `woorkspace-whatsapp`, builda o [`Dockerfile`](../Dockerfile) do
repositório [`https://github.com/jmjp/woorkspace-whatsapp`](https://github.com/jmjp/woorkspace-whatsapp)
e persiste a sessão do WhatsApp em um volume montado em `/data`.

| Item | Valor |
| --- | --- |
| Painel Dokploy | `http://13.140.236.19:3000` |
| Projeto | `woorkspace-whatsapp` (separado) |
| Application | `woorkspace-whatsapp` |
| Repositório | `https://github.com/jmjp/woorkspace-whatsapp.git` (branch `main`) |
| Build | Dockerfile na raiz (`Dockerfile`, contexto `.`) |
| Porta do container | `8080` |
| Domínio planejado | `https://whatsapp.13.140.236.19.sslip.io` |
| Certificado | Let's Encrypt (Traefik do Dokploy) |
| Volume | volume nomeado montado em `/data` |
| Healthcheck | `GET /healthz` a cada 30 s (definido no Dockerfile) |
| Automação | [`ops/dokploy/deploy.py`](../ops/dokploy/deploy.py) |

> `whatsapp.13.140.236.19.sslip.io` usa o serviço `sslip.io`, que resolve qualquer
> `*.13.140.236.19.sslip.io` para o IP `13.140.236.19`. Isso permite HTTPS com Let's Encrypt sem
> DNS próprio. Quando houver um subdomínio real de `woorkspace.com.br`, troque o domínio (veja
> [Mudança de domínio](#mudança-de-domínio)).

---

## Pré-requisitos

- Acesso ao painel do Dokploy (`http://13.140.236.19:3000`) com usuário/senha;
- O repositório `woorkspace-whatsapp` publicado no GitHub (branch `main`);
- VPS com Docker/Traefik do Dokploy funcionando e portas 80/443 abertas;
- Uma **API key forte** para o gateway (pode ser gerada pelo script ou por você);
- Um **número de WhatsApp dedicado** para parear depois do deploy;
- Para a automação: Python 3.10+ com `requests` (`python -m pip install requests`);
- Opcional: um receiver de webhooks do woorkspace já criado (URL + segredo).

Gere a API key com:

```bash
openssl rand -hex 24     # 48 caracteres hexadecimais
```

Ela será usada em **dois lugares**: `GATEWAY_API_KEYS` (ambiente do gateway) e segredo
`WHATSAPP_API_KEY` da integração no woorkspace. Guarde em um gerenciador de segredos.

---

## Opção A — deploy automatizado com `deploy.py`

O script provisiona (de forma idempotente) projeto, application, origem git, build por
Dockerfile, variáveis de ambiente, volume `/data`, domínio com HTTPS e dispara o deploy.

### Variáveis do script

| Variável | Padrão | Uso |
| --- | --- | --- |
| `DOKPLOY_URL` | `http://13.140.236.19:3000` | URL do painel |
| `DOKPLOY_EMAIL` | — (obrigatória) | Login do Dokploy |
| `DOKPLOY_PASS` | — (obrigatória) | Senha do Dokploy |
| `WOORKSPACE_WHATSAPP_API_KEY` | gerada | API key do gateway (se vazia, gera `secrets.token_hex(24)`) |
| `WOORKSPACE_WHATSAPP_PROJECT` | `woorkspace-whatsapp` | Nome do projeto |
| `WOORKSPACE_WHATSAPP_APP` | `woorkspace-whatsapp` | Nome da application |
| `WOORKSPACE_WHATSAPP_GIT_URL` | `https://github.com/jmjp/woorkspace-whatsapp.git` | Repositório |
| `WOORKSPACE_WHATSAPP_GIT_BRANCH` | `main` | Branch |
| `WOORKSPACE_WHATSAPP_DOMAIN` | `whatsapp.13.140.236.19.sslip.io` | Domínio público |
| `WOORKSPACE_WHATSAPP_WEBHOOK_URL` | — | `GATEWAY_WEBHOOK_URL` (opcional) |
| `WOORKSPACE_WHATSAPP_WEBHOOK_SECRET` | — | `GATEWAY_WEBHOOK_SECRET` (obrigatório se a URL existir) |
| `WOORKSPACE_WHATSAPP_WEBHOOK_KEY` | — | `GATEWAY_WEBHOOK_HEADERS=X-Woo-Key=...` (chave `whk_...` do receiver do woorkspace) |
| `WOORKSPACE_WHATSAPP_WEBHOOK_EVENTS` | `message.received` | `GATEWAY_WEBHOOK_EVENTS` (ex.: `message.received,message.receipt`; recibos são opt-in) |

### Execução

```bash
cd woorkspace-whatsapp
python -m pip install requests

export DOKPLOY_URL="http://13.140.236.19:3000"
export DOKPLOY_EMAIL="seu-email"
export DOKPLOY_PASS="sua-senha"

# Provisiona/atualiza e faz o deploy (idempotente)
python ops/dokploy/deploy.py apply
```

Ao final, o script:

- grava o estado local em `ops/dokploy/state.local.json` (modo `0600`, **ignorado pelo git**);
- imprime a API key (gerada ou fornecida via `WOORKSPACE_WHATSAPP_API_KEY`) no final da execução;
- imprime a URL do painel do gateway (`https://<domínio>/ui`).

> **Segurança:** `state.local.json` contém a API key gerada e, quando persistidos, `webhook_url`,
> `webhook_secret`, `webhook_key` e `webhook_events`. Trate como segredo, não comite e não cole em
> tickets. O comando `state` mostra o estado ocultando `webhook_secret` e `webhook_key`; `apply`
> imprime a API key apenas no final, de propósito.

### Comandos disponíveis

| Comando | O que faz |
| --- | --- |
| `python ops/dokploy/deploy.py apply` | Cria/atualiza tudo e dispara o deploy (use `--no-deploy` para só configurar) |
| `python ops/dokploy/deploy.py deploy` | Apenas dispara um novo deploy e aguarda o status |
| `python ops/dokploy/deploy.py env` | Reaplica o ambiente salvo (sem disparar deploy) |
| `python ops/dokploy/deploy.py status` | Resume application, domínio, mounts e últimos deploys |
| `python ops/dokploy/deploy.py state` | Mostra o estado local (sem `webhook_secret`/`webhook_key`) |

O script usa a API tRPC do Dokploy (`/api/trpc/...`) com login por `/api/auth/sign-in/email`,
retentando em `429`. As rotas usadas dependem da versão do Dokploy; se alguma rota não existir,
rode o sondador somente-leitura [`ops/dokploy/probe_routes.py`](../ops/dokploy/probe_routes.py)
e ajuste o script/versão.

### O que o `apply` configura

1. **Projeto** `woorkspace-whatsapp` (cria se não existir).
2. **Application** `woorkspace-whatsapp` no environment do projeto.
3. **Origem git** custom: URL do GitHub, branch `main`, build path `/`.
4. **Build** `dockerfile`: `Dockerfile`, contexto `.`, cache desabilitado e build arg
   `VERSION=<state.version>` (`1.0.0` por padrão; aparece em `/healthz`).
5. **Ambiente** (`createEnvFile`): as variáveis da tabela abaixo, incluindo a API key gerada e,
   quando informados, `GATEWAY_WEBHOOK_URL`, `GATEWAY_WEBHOOK_SECRET`,
   `GATEWAY_WEBHOOK_HEADERS=X-Woo-Key=...` e `GATEWAY_WEBHOOK_EVENTS` (padrão
   `message.received`).
6. **Volume** nomeado em `/data` (nome `<appName>-data`, normalmente
   `woorkspace-whatsapp-data`).
7. **Domínio** `whatsapp.13.140.236.19.sslip.io` na porta `8080`, `https: true`,
   `certificateType: letsencrypt`.
8. **Deploy** e acompanhamento até `done`/`error`/`cancelled` (timeout de 900 s).

> **Webhook no script:** o `build_env` inclui `GATEWAY_WEBHOOK_URL`/`GATEWAY_WEBHOOK_SECRET`
> quando `WOORKSPACE_WHATSAPP_WEBHOOK_URL` e `WOORKSPACE_WHATSAPP_WEBHOOK_SECRET` estão definidas
> (ou salvas como `webhook_url`/`webhook_secret` no estado), adiciona
> `GATEWAY_WEBHOOK_HEADERS=X-Woo-Key=...` quando `WOORKSPACE_WHATSAPP_WEBHOOK_KEY` (ou
> `webhook_key` no estado) existe e grava `GATEWAY_WEBHOOK_EVENTS` (padrão `message.received`,
> sobrescrito por `WOORKSPACE_WHATSAPP_WEBHOOK_EVENTS`/`webhook_events` no estado). O script
> **persiste** `webhook_url`, `webhook_secret`, `webhook_key` e `webhook_events` no
> `state.local.json` quando passados por ambiente em `env`/`apply`; depois disso, as próximas
> execuções reutilizam os valores sem precisar reexportá-los. Sem a `X-Woo-Key`, o receptor do woorkspace responde
> `401`. Sem `message.receipt` em `GATEWAY_WEBHOOK_EVENTS`, recibos não são entregues (padrão
> seguro contra loop).

Depois do primeiro deploy, **pareie o número** em `https://<domínio>/ui` (veja
[README › Como parear](../README.md#como-parear) e
[OPERAÇÃO › Pareamento](OPERACAO.md#2-pareamento-e-sessão)).

---

## Opção B — deploy manual pelo painel

Use esta opção se preferir operar pelo painel ou se a API do Dokploy mudar.

### 1. Criar o projeto

1. Acesse `http://13.140.236.19:3000`.
2. **Projects → Create Project**.
3. Nome: `woorkspace-whatsapp`; descrição: “Gateway WhatsApp (whatsmeow) — projeto separado do
   woorkspace”.
4. Abra o projeto e entre no environment de produção.

### 2. Criar a application

1. **Create Application** → nome `woorkspace-whatsapp`.
2. Em **General**:
   - **Source**: GitHub (ou Custom Git) → `https://github.com/jmjp/woorkspace-whatsapp.git`
   - **Branch**: `main`
   - **Build Path**: `/`
3. Em **Build**:
   - **Build Type**: `Dockerfile`
   - **Dockerfile**: `Dockerfile`
   - **Docker Context Path**: `.`
   - (opcional) **Build Args**: `VERSION=<tag-ou-commit>`. Sem isso, a imagem usa `VERSION=dev`
     e `/healthz` mostrará `"version":"dev"`.

### 3. Configurar variáveis de ambiente

Em **Environment**, cole (uma por linha):

```env
GATEWAY_ADDR=:8080
GATEWAY_DATA_DIR=/data
GATEWAY_LOG_LEVEL=info
GATEWAY_API_KEYS=<sua-api-key>
GATEWAY_AUTO_PAIR=true
GATEWAY_PUBLIC_BASE_URL=https://whatsapp.13.140.236.19.sslip.io
GATEWAY_MAX_MEDIA_BYTES=16777216
GATEWAY_MAX_TEXT_CHARS=16000
GATEWAY_MAX_BULK_ITEMS=50
GATEWAY_RATE_PER_MINUTE=240
GATEWAY_SEND_TIMEOUT=20s
GATEWAY_MEDIA_TIMEOUT=45s
GATEWAY_ALLOW_HTTP_MEDIA=false
# opcional (webhook de saída — URL + secret juntos; header X-Woo-Key para o receiver)
# GATEWAY_WEBHOOK_URL=https://api.woorkspace.com.br/hooks/<receiverID>
# GATEWAY_WEBHOOK_SECRET=<segredo-do-hmac>
# GATEWAY_WEBHOOK_HEADERS=X-Woo-Key=whk_...
# GATEWAY_WEBHOOK_EVENTS=message.received
```

`GATEWAY_API_KEYS` é **obrigatória** e cada chave precisa ter **≥ 16 caracteres**; sem ela o
container reinicia com erro de configuração. Se definir `GATEWAY_WEBHOOK_URL`, defina também
`GATEWAY_WEBHOOK_SECRET`, senão o boot falha. `GATEWAY_WEBHOOK_HEADERS` é opcional, mas é o que
carrega a `X-Woo-Key` exigida pelo receptor; formato inválido/header interno reservado derruba o
boot. `GATEWAY_WEBHOOK_EVENTS` tem padrão `message.received`; valor desconhecido derruba o boot.
Recibos (`message.receipt`) são **opt-in** e só devem ser ligados com receiver/regra separados.
Referência completa: [`.env.example`](../.env.example) e
[README › Configuração](../README.md#configuração).

### 4. Criar o volume persistente

Em **Mounts → Add Mount**:

- **Type**: Volume
- **Mount Path**: `/data`
- **Volume Name**: `woorkspace-whatsapp-data` (ou deixe o Dokploy nomear)

`/data` guarda `whatsmeow.db` (sessão) e `gateway.db` (histórico/recibos/fila). **Sem volume, o
número precisa ser pareado a cada deploy.** A imagem cria `/data` com dono do usuário `gateway`
(non-root) e um volume nomeado herda esse dono na criação; se usar **bind mount** no host, garanta
que o diretório seja gravável pelo UID do usuário do container.

### 5. Configurar domínio e HTTPS

Em **Domains → Add Domain**:

- **Host**: `whatsapp.13.140.236.19.sslip.io`
- **Path**: `/`
- **Container Port**: `8080`
- **HTTPS**: ligado
- **Certificate**: Let's Encrypt
- **Domain Type**: Application

O Traefik do Dokploy emite o certificado. `sslip.io` já resolve `whatsapp.13.140.236.19.sslip.io`
para `13.140.236.19`; não é necessário criar DNS.

### 6. Deploy

1. Clique em **Deploy**.
2. Acompanhe **Deployments/Logs** até `done`.
3. O healthcheck do container usa `wget` em `http://127.0.0.1:8080/healthz`; se ficar
   `unhealthy`, veja [Troubleshooting](#troubleshooting).

### 7. Verificação pós-deploy

```bash
BASE="https://whatsapp.13.140.236.19.sslip.io"
KEY="<sua-api-key>"

curl -sS "$BASE/healthz" | jq
curl -sS "$BASE/readyz" | jq
curl -sS -o /dev/null -w '%{http_code}\n' "$BASE/openapi.yaml"
curl -sS -H "X-API-Key: $KEY" "$BASE/api/v1/status" | jq

# Deve retornar 401 sem chave (prova que a autenticação está ativa)
curl -sS -o /dev/null -w '%{http_code}\n' "$BASE/api/v1/status"
```

Checklist mínimo:

- [ ] `https://<domínio>/healthz` responde `{"data":{"status":"ok",...}}`;
- [ ] `https://<domínio>/readyz` responde `200` com `"whatsapp":"..."`;
- [ ] `https://<domínio>/openapi.yaml` responde `200` (é o que o woorkspace importa);
- [ ] `https://<domínio>/ui` abre o painel;
- [ ] `/api/v1/status` com a API key responde `200` e `401` sem ela;
- [ ] número pareado (`state: "connected"`, `logged_in: true`);
- [ ] um envio de teste chegou no celular;
- [ ] (opcional) `POST /api/v1/webhooks/test` retornou `202` e o receptor recebeu um receipt.

### Configurar o webhook de entrada (receiver do woorkspace)

1. Crie o receiver no módulo de **Webhooks** do woorkspace e copie a URL
   (`https://api.woorkspace.com.br/hooks/{receiverID}`) e a chave `whk_...` exibida **uma única
   vez** na criação.
2. Exporte as variáveis e reaplique o ambiente:

   ```bash
   export WOORKSPACE_WHATSAPP_WEBHOOK_URL="https://api.woorkspace.com.br/hooks/<receiverID>"
   export WOORKSPACE_WHATSAPP_WEBHOOK_SECRET="<segredo-do-hmac>"
   export WOORKSPACE_WHATSAPP_WEBHOOK_KEY="whk_..."
   export WOORKSPACE_WHATSAPP_WEBHOOK_EVENTS="message.received"

   python ops/dokploy/deploy.py env
   python ops/dokploy/deploy.py deploy
   ```

   O `env` grava `GATEWAY_WEBHOOK_URL`, `GATEWAY_WEBHOOK_SECRET`,
   `GATEWAY_WEBHOOK_HEADERS=X-Woo-Key=...` e `GATEWAY_WEBHOOK_EVENTS` no ambiente e persiste os
   valores no `state.local.json`; o `deploy` aplica no container. O `apply` também faz as duas
   etapas. Mantenha `GATEWAY_WEBHOOK_EVENTS=message.received` (padrão) a menos que haja um
   receiver/regra **separados** para recibos — habilitar `message.receipt` em uma regra que
   responde mensagens causa loop.

3. Teste e confira o receipt:

   ```bash
   curl -s -X POST -H "X-API-Key: $KEY" "$BASE/api/v1/webhooks/test" | jq
   # { "data": { "enqueued": true } }
   ```

   O `webhook.test` deve chegar ao receiver com `X-Woo-Key`, `X-Woo-Signature` e
   `X-Woo-Delivery`; confira o receipt no woorkspace e `counters.webhooks_pending` voltando a 0.
   Passo a passo e contrato do receiver: [INTEGRAÇÃO › Webhook de entrada](INTEGRACAO-WOORKSPACE.md#webhook-de-entrada).

---

## Atualização de versão

O código novo entra por `git push` na branch `main`. O Dokploy pode estar com **Auto Deploy**
ligado; se não estiver, dispare manualmente.

**Via script:**

```bash
git push origin main
python ops/dokploy/deploy.py deploy    # dispara e espera o status
```

**Via painel:** **Application → Deployments → Deploy** (ou *Redeploy*).

Cuidados:

- O schema do SQLite é idempotente (`CREATE TABLE IF NOT EXISTS`), então atualizar a imagem não
  exige migração manual. **Não** apague o volume em atualizações.
- Rode com **uma única réplica/instância**. Duas instâncias com o mesmo `/data` disputam a sessão
  do WhatsApp e provocam `StreamReplaced` (o WhatsApp derruba um dos dispositivos).
- Se a atualização mexer em domínio/OpenAPI, veja [Mudança de domínio](#mudança-de-domínio).
- Se a atualização mudar o **manifesto/OpenAPI/schema da integração** (ex.: IDs `z_*`,
  `artifact_url` e o input `content` do `send_media`), clique em **Sincronizar OpenAPI** na
  integração existente (ou peça ao Copilot), confira o segredo `WHATSAPP_API_KEY` e inicie uma
  **nova conversa** com o Copilot. A sincronização mantém o mesmo `integration_id`; a automação
  valida o payload contra o **schema salvo na integração**, então sem sincronizar campos novos
  como `content` falham e campos desconhecidos são rejeitados
  (`additionalProperties: false`).
  ([como sincronizar](INTEGRACAO-WOORKSPACE.md#sincronizar-o-contrato-openapi-na-integração-existente)).
- A versão exibida em `/healthz` e `/api/v1/status` depende do build arg `VERSION`.
  - Pelo **`deploy.py`**, o build arg é enviado como `VERSION=<state.version>` (o estado começa
    com `1.0.0`), então a imagem mostra `1.0.0` por padrão; para outra versão, ajuste o estado ou
    o script antes do deploy.
  - Em deploy **manual** sem Build Args, a imagem fica `dev`.
  - `make docker-build VERSION=<tag>` também injeta a versão no binário.
- O CI em [`.github/workflows/ci.yml`](../.github/workflows/ci.yml) roda `go vet`, testes, `gofmt`
  e build Docker em push/PR para `main`. Ele **não** faz o deploy; garanta que o CI passou antes
  de disparar o Dokploy.

---

## Rollback

**Pelo painel (recomendado):**

1. **Application → Deployments**.
2. Localize o deploy anterior que estava bom.
3. Use **Rollback/Redeploy** dessa versão.
4. Confirme em `/healthz`, `/readyz` e `/api/v1/status`.

**Pelo git:**

```bash
git revert <commit-ruim>      # ou git reset/checkout de uma tag boa
git push origin main
python ops/dokploy/deploy.py deploy
```

Pontos de atenção:

- O volume **não** é revertido; dados novos permanecem. O schema é aditivo, mas se um rollback
  para uma versão muito antiga encontrar tabelas/colunas que ela não conhece, valide em staging
  ou restaure também um backup compatível.
- Se o problema for de configuração (API key, webhook, domínio), reverta a variável no painel e
  faça **Deploy** de novo — não é necessário rollback de código.
- Rollback não desfaz um logout/pareamento feito no WhatsApp: se a sessão foi encerrada no
  celular, será preciso parear de novo.

---

## Backup do volume

O volume `/data` contém **credenciais de sessão do WhatsApp** (`whatsmeow.db`) e o histórico/fila
(`gateway.db`, `gateway.db-wal`, `gateway.db-shm`). Backup é obrigatório antes de mudanças
arriscadas e recomendado diariamente.

### O que incluir

| Item | Onde |
| --- | --- |
| Volume `/data` (sessão + banco) | volume Docker (ex.: `woorkspace-whatsapp-data`) |
| Variáveis de ambiente | painel Dokploy (Environment) |
| API key / segredo do webhook | gerenciador de segredos da equipe |
| Manifesto/OpenAPI (versão em uso) | git |

### Backup consistente (container parado)

SQLite em WAL: o jeito mais simples de garantir consistência é parar o serviço antes de copiar.

```bash
# Descubra o nome real do volume
docker volume ls | grep -i woorkspace

# Pare o container da application no Dokploy (ou docker stop <container>)
# Depois copie o volume:
docker run --rm \
  -v woorkspace-whatsapp-data:/data:ro \
  -v "$PWD/backups:/backup" \
  alpine sh -c 'tar czf /backup/whatsapp-$(date +%F-%H%M).tgz -C /data .'

# Suba o serviço novamente
```

### Backup “a quente” (sem parar)

Use o backup online do SQLite para os bancos e copie o restante. Exemplo:

```bash
docker run --rm -v woorkspace-whatsapp-data:/data -v "$PWD/backups:/backup" alpine sh -c '
  apk add --no-cache sqlite >/dev/null &&
  sqlite3 /data/gateway.db ".backup /backup/gateway.db" &&
  sqlite3 /data/whatsmeow.db ".backup /backup/whatsmeow.db"
'
```

> Em caso de dúvida, pare o serviço. O custo é uma janela curta sem envio, não um backup inválido.

### Boas práticas

- Cifre o backup em repouso (ele contém a sessão); restrinja acesso.
- Guarde cópia **fora** da VPS (S3/backup do provedor) com retenção (ex.: 7 diários + 4 semanais).
- Teste a restauração periodicamente em ambiente separado.
- O Dokploy também oferece backups de volume (destino S3) em versões com esse recurso; se
  disponível no seu painel, use-o como camada extra, mas mantenha o backup manual documentado.

### Restauração

1. Pare o serviço no Dokploy (evita escrita concorrente).
2. Restaure o tar no volume:

   ```bash
   docker run --rm \
     -v woorkspace-whatsapp-data:/data \
     -v "$PWD/backups:/backup:ro" \
     alpine sh -c 'find /data -mindepth 1 -maxdepth 1 -exec rm -rf {} + &&
                   tar xzf /backup/whatsapp-2026-11-29.tgz -C /data'
   ```

3. Suba o serviço e confira `GET /api/v1/status`: `logged_in: true`, `state: "connected"`.
4. Se a sessão estiver inválida (o celular removeu o dispositivo), faça logout/pareamento novo.
5. **Não** restaure um backup antigo por cima de uma sessão nova pareada em outro número sem
   antes decidir qual é a verdadeira; sessões concorrentes geram `StreamReplaced`.

---

## Mudança de domínio

Quando houver um subdomínio real (ex.: `whatsapp.woorkspace.com.br`), a troca exige mais do que
o domínio no Dokploy:

1. **DNS**: crie o registro A/CNAME apontando para `13.140.236.19` (ou CNAME do provedor).
2. **Dokploy**: atualize/adicionar o domínio na application, porta `8080`, HTTPS + Let's Encrypt.
3. **Ambiente**: `GATEWAY_PUBLIC_BASE_URL=https://<novo-domínio>` e faça deploy.
4. **OpenAPI embutido**: edite `servers[0].url` em
   [`internal/api/openapi.yaml`](../internal/api/openapi.yaml) — o documento é embutido no binário
   e **não** usa `GATEWAY_PUBLIC_BASE_URL`. Sem isso, quem importar por URL verá o domínio antigo.
5. **Manifesto**: atualize `base_url` em
   [`integrations/woorkspace-integration.json`](../integrations/woorkspace-integration.json) ou
   regenere pelo importador (veja
   [INTEGRAÇÃO › Regenerar e validar](INTEGRACAO-WOORKSPACE.md#regenerar-e-validar-o-manifesto)).
6. Rode `make integration-verify`, commit, push e deploy.
7. No woorkspace, clique em **Sincronizar OpenAPI** na integração e confira o `base_url`.
8. Opcional: mantenha o domínio antigo respondendo por um período (redirect/alias) durante a
   migração.

---

## Troubleshooting

### Build falha

| Sintoma | O que verificar |
| --- | --- |
| `repository not found` / auth | Repositório privado? Configure deploy key/token no Dokploy; confira URL e branch `main` |
| Erro no `go mod download` | Conectividade do builder; `go.sum` commitado; versão `golang:1.27-alpine` disponível |
| `Dockerfile not found` | Build Path `/`, Dockerfile `Dockerfile`, contexto `.` |
| Build muito lento / sem cache | `dockerBuildCache: false` no script; para builds frequentes, avalie habilitar cache no painel |
| Disco cheio | `df -h` na VPS; limpe imagens/builds antigos (`docker system df`) |
| Versão inesperada (`dev`/`1.0.0`) | Defina **Build Arg** `VERSION=<tag>` no Dokploy; o `deploy.py` envia `VERSION` a partir do estado (padrão `1.0.0`) |

### Container sobe e reinicia (CrashLoop)

Veja os logs da application. Causas comuns:

- `config: GATEWAY_API_KEYS é obrigatório`: defina a variável (≥ 16 caracteres por chave);
- `GATEWAY_WEBHOOK_SECRET é obrigatório quando GATEWAY_WEBHOOK_URL está definido`;
- `GATEWAY_PUBLIC_BASE_URL inválida` / `GATEWAY_WEBHOOK_URL inválida`;
- `GATEWAY_WEBHOOK_HEADERS` inválido (sem `Nome=Valor`/valor vazio, nome de header inválido ou
  tentativa de sobrescrever header interno);
- `GATEWAY_MAX_MEDIA_BYTES fora da faixa` / `GATEWAY_SEND_TIMEOUT fora da faixa`;
- permissão no `/data` (`criar diretório de dados` / `abrir sessão`): volume errado ou bind mount
  sem permissão para o usuário non-root do container.

### Domínio/HTTPS não funciona

| Sintoma | O que verificar |
| --- | --- |
| `NXDOMAIN` | `dig +short whatsapp.13.140.236.19.sslip.io` deve retornar `13.140.236.19`; para domínio próprio, confira o DNS |
| 404 do Traefik | Domínio não associado à application ou **Container Port** diferente de `8080` |
| 502 Bad Gateway | Container não está escutando/`unhealthy`; veja logs e healthcheck |
| Certificado inválido/expirado | Logs do Traefik; portas 80/443 abertas; rate limit do Let's Encrypt; remova/recrie o domínio |
| HTTP funciona, HTTPS não | `https: true` e `certificateType: letsencrypt` no domínio |
| Redireciona para domínio antigo | `GATEWAY_PUBLIC_BASE_URL` e OpenAPI (`servers[0].url`) desatualizados |

### Healthcheck falhando

- O Dockerfile usa `wget -qO- http://127.0.0.1:8080/healthz`; o processo precisa estar escutando
  em `:8080` dentro do container (`GATEWAY_ADDR`).
- `/healthz` é **liveness** (processo vivo) e não depende do WhatsApp; se ele falha, o problema é
  processo/porta, não pareamento.
- `/readyz` retorna `503` quando o banco está inacessível — se `/readyz` falha mas `/healthz` não,
  verifique o volume `/data` e permissões.
- `start_period` de 20 s no Dockerfile: primeiros segundos após o deploy podem aparecer como
  `starting`; aguarde.

### WhatsApp desconectado logo após o deploy

- Consulte `GET /api/v1/status` (`state`, `last_error`) e os logs (`WhatsApp desconectado;
  tentando reconectar`, `outra instância conectou com a mesma sessão`).
- `StreamReplaced` = mais de uma instância usando a mesma sessão. Garanta **1 réplica** e que o
  container antigo foi encerrado durante o deploy.
- Se o celular removeu o dispositivo ou a sessão foi invalidada, faça logout e pareie novamente
  em `/ui`.

### Webhook não chega no woorkspace

- `POST /api/v1/webhooks/test` retorna `409`? O webhook está desligado: falta
  `GATEWAY_WEBHOOK_URL`/`GATEWAY_WEBHOOK_SECRET` no ambiente (e o deploy precisa ser refeito).
- Logs `webhook falhou; reagendado` mostram o erro do receptor (HTTP, TLS, DNS). Confira a URL,
  o segredo e se o receptor responde `2xx`.
- `401` do receptor = `X-Woo-Key` ausente/errada em `GATEWAY_WEBHOOK_HEADERS` ou receiver
  revogado/desabilitado. Confira o header no ambiente do serviço e recrie o receiver se a chave
  foi perdida.
- Recibos (`message.receipt`) não chegam por padrão: o evento precisa estar em
  `GATEWAY_WEBHOOK_EVENTS` e ter regra/receiver que o aceitem. Não habilite recibos na mesma
  regra que responde mensagens (loop).
- `counters.webhooks_pending` em `/api/v1/status` crescendo = fila acumulando.
- Muitos `message.receipt` em sequência e `counters.outbound` crescendo rápido = possível loop de
  respostas; siga [OPERAÇÃO › Loop de respostas](OPERACAO.md#76-loop-de-respostas-mensagens-em-rajada).
- Detalhes de autenticação/assinatura/header estão em
  [INTEGRAÇÃO › Webhook de entrada](INTEGRACAO-WOORKSPACE.md#webhook-de-entrada).

---

## Operação contínua

Depois do deploy, o dia a dia (pareamento, monitoramento, limites, rotação de API key e incidentes)
está em [OPERACAO.md](OPERACAO.md). Para importar e usar a integração no woorkspace, veja
[INTEGRACAO-WOORKSPACE.md](INTEGRACAO-WOORKSPACE.md).
