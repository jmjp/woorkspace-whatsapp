"""Provisiona e faz o deploy do woorkspace-whatsapp no Dokploy.

O gateway é um projeto SEPARADO no painel: projeto `woorkspace-whatsapp`,
application com build de Dockerfile a partir do GitHub, volume `/data`,
domínio com HTTPS (Let's Encrypt) e deploy.

Uso:
    DOKPLOY_URL=http://13.140.236.19:3000 \
    DOKPLOY_EMAIL=admin@... DOKPLOY_PASS=... \
    python ops/dokploy/deploy.py apply

    python ops/dokploy/deploy.py status
    python ops/dokploy/deploy.py deploy     # só dispara um novo deploy
    python ops/dokploy/deploy.py env        # reaplica o ambiente salvo

O estado (ids e a API key gerada) fica em `ops/dokploy/state.local.json`, que é
ignorado pelo git. A API key NUNCA é impressa em log: use `state` para vê-la.
"""

from __future__ import annotations

import argparse
import json
import os
import secrets
import sys
import time
from pathlib import Path

import requests

BASE = os.environ.get("DOKPLOY_URL", "http://13.140.236.19:3000").rstrip("/")
EMAIL = os.environ.get("DOKPLOY_EMAIL", "")
PASSWORD = os.environ.get("DOKPLOY_PASS", "")

PROJECT_NAME = os.environ.get("WOORKSPACE_WHATSAPP_PROJECT", "woorkspace-whatsapp")
APP_NAME = os.environ.get("WOORKSPACE_WHATSAPP_APP", "woorkspace-whatsapp")
GIT_URL = os.environ.get("WOORKSPACE_WHATSAPP_GIT_URL", "https://github.com/jmjp/woorkspace-whatsapp.git")
GIT_BRANCH = os.environ.get("WOORKSPACE_WHATSAPP_GIT_BRANCH", "main")
DOMAIN = os.environ.get("WOORKSPACE_WHATSAPP_DOMAIN", "whatsapp.13.140.236.19.sslip.io")
CONTAINER_PORT = 8080

STATE_PATH = Path(__file__).resolve().parent / "state.local.json"


# --------------------------------------------------------------------------
# tRPC helpers
# --------------------------------------------------------------------------
class Dokploy:
    def __init__(self, base: str, email: str, password: str) -> None:
        if not email or not password:
            raise SystemExit("defina DOKPLOY_EMAIL e DOKPLOY_PASS")
        self.base = base
        self.session = requests.Session()
        last_error = ""
        for attempt in range(8):
            response = self.session.post(
                base + "/api/auth/sign-in/email",
                json={"email": email, "password": password, "rememberMe": True},
                timeout=30,
            )
            if response.status_code == 200:
                return
            if response.status_code == 429:
                wait = 20 * (attempt + 1)
                print(f"login rate-limited; aguardando {wait}s", flush=True)
                time.sleep(wait)
                continue
            last_error = f"HTTP {response.status_code}: {response.text[:200]}"
            time.sleep(3)
        raise SystemExit(f"login falhou: {last_error}")

    def query(self, route: str, payload: dict | None = None) -> dict:
        params = {}
        if payload is not None:
            params["input"] = json.dumps({"json": payload})
        response = self.session.get(self.base + "/api/trpc/" + route, params=params, timeout=60)
        if response.status_code != 200:
            raise SystemExit(f"{route}: HTTP {response.status_code}: {response.text[:400]}")
        data = response.json()
        return data.get("result", {}).get("data", {}).get("json", data)

    def mutate(self, route: str, payload: dict) -> dict:
        response = self.session.post(self.base + "/api/trpc/" + route, json={"json": payload}, timeout=120)
        if response.status_code != 200:
            raise SystemExit(f"{route}: HTTP {response.status_code}: {response.text[:800]}")
        data = response.json()
        return data.get("result", {}).get("data", {}).get("json", data)


# --------------------------------------------------------------------------
# Estado local
# --------------------------------------------------------------------------
def load_state() -> dict:
    if STATE_PATH.exists():
        return json.loads(STATE_PATH.read_text(encoding="utf-8"))
    return {}


def save_state(state: dict) -> None:
    STATE_PATH.parent.mkdir(parents=True, exist_ok=True)
    STATE_PATH.write_text(json.dumps(state, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    try:
        STATE_PATH.chmod(0o600)
    except OSError:
        pass


def ensure_api_key(state: dict) -> str:
    key = os.environ.get("WOORKSPACE_WHATSAPP_API_KEY") or state.get("api_key")
    if key:
        return key
    key = secrets.token_hex(24)
    print("API key nova gerada (fica salva em ops/dokploy/state.local.json)")
    return key


def build_env(state: dict) -> str:
    public_url = f"https://{DOMAIN}"
    lines = [
        "GATEWAY_ADDR=:8080",
        "GATEWAY_DATA_DIR=/data",
        "GATEWAY_LOG_LEVEL=info",
        f"GATEWAY_API_KEYS={state['api_key']}",
        "GATEWAY_AUTO_PAIR=true",
        f"GATEWAY_PUBLIC_BASE_URL={public_url}",
        "GATEWAY_MAX_MEDIA_BYTES=16777216",
        "GATEWAY_MAX_TEXT_CHARS=16000",
        "GATEWAY_MAX_BULK_ITEMS=50",
        "GATEWAY_RATE_PER_MINUTE=240",
        "GATEWAY_SEND_TIMEOUT=20s",
        "GATEWAY_MEDIA_TIMEOUT=45s",
        "GATEWAY_ALLOW_HTTP_MEDIA=false",
    ]
    webhook_url = os.environ.get("WOORKSPACE_WHATSAPP_WEBHOOK_URL") or state.get("webhook_url")
    webhook_secret = os.environ.get("WOORKSPACE_WHATSAPP_WEBHOOK_SECRET") or state.get("webhook_secret")
    webhook_key = os.environ.get("WOORKSPACE_WHATSAPP_WEBHOOK_KEY") or state.get("webhook_key")
    if webhook_url and webhook_secret:
        lines.append(f"GATEWAY_WEBHOOK_URL={webhook_url}")
        lines.append(f"GATEWAY_WEBHOOK_SECRET={webhook_secret}")
        # O receptor de webhooks de entrada do woorkspace autentica por X-Woo-Key
        # (chave bruta devolvida uma única vez na criação do receiver).
        if webhook_key:
            lines.append(f"GATEWAY_WEBHOOK_HEADERS=X-Woo-Key={webhook_key}")
        # Só eventos de entrada por padrão: entregar message.receipt realimenta
        # regras de resposta (resposta -> recibo -> webhook -> resposta...).
        events = os.environ.get("WOORKSPACE_WHATSAPP_WEBHOOK_EVENTS") or state.get("webhook_events") or "message.received"
        lines.append(f"GATEWAY_WEBHOOK_EVENTS={events}")
    return "\n".join(lines) + "\n"


# --------------------------------------------------------------------------
# Etapas
# --------------------------------------------------------------------------
def find_project(client: Dokploy) -> dict | None:
    for project in client.query("project.all"):
        if project.get("name") == PROJECT_NAME:
            return project
    return None


def ensure_project(client: Dokploy, state: dict) -> dict:
    project = find_project(client)
    if project:
        print(f"projeto existente: {project['projectId']}")
        state["project_id"] = project["projectId"]
        return project
    print("criando projeto", PROJECT_NAME)
    client.mutate("project.create", {
        "name": PROJECT_NAME,
        "description": "Gateway WhatsApp (whatsmeow) para o módulo de integrações — projeto separado do woorkspace",
    })
    project = find_project(client)
    if not project:
        raise SystemExit("projeto criado mas não apareceu em project.all")
    state["project_id"] = project["projectId"]
    return project


def environment_id(project: dict) -> str:
    environments = project.get("environments") or []
    if not environments:
        raise SystemExit("projeto sem environment de produção")
    return environments[0]["environmentId"]


def find_application(client: Dokploy, project: dict, state: dict) -> dict | None:
    if state.get("application_id"):
        try:
            return client.query("application.one", {"applicationId": state["application_id"]})
        except SystemExit:
            pass
    for environment in project.get("environments") or []:
        for application in environment.get("applications") or []:
            if application.get("name") == APP_NAME:
                return client.query("application.one", {"applicationId": application["applicationId"]})
    return None


def ensure_application(client: Dokploy, project: dict, state: dict) -> dict:
    application = find_application(client, project, state)
    if application:
        print(f"application existente: {application['applicationId']} ({application.get('appName')})")
    else:
        print("criando application", APP_NAME)
        client.mutate("application.create", {
            "name": APP_NAME,
            "description": "Gateway WhatsApp via whatsmeow",
            "environmentId": environment_id(project),
        })
        project = find_project(client) or project
        application = find_application(client, project, state)
        if not application:
            raise SystemExit("application criada mas não apareceu no ambiente")
    state["application_id"] = application["applicationId"]
    state["app_name"] = application.get("appName")
    return application


def configure_source(client: Dokploy, application: dict) -> None:
    app_id = application["applicationId"]
    print("configurando origem git:", GIT_URL, GIT_BRANCH)
    client.mutate("application.saveGitProvider", {
        "applicationId": app_id,
        "customGitUrl": GIT_URL,
        "customGitBranch": GIT_BRANCH,
        "customGitBuildPath": "/",
        "watchPaths": [],
        "enableSubmodules": False,
    })
    print("configurando build por Dockerfile")
    client.mutate("application.saveBuildType", {
        "applicationId": app_id,
        "buildType": "dockerfile",
        "dockerfile": "Dockerfile",
        "dockerContextPath": ".",
        "dockerBuildStage": "",
        "herokuVersion": "",
        "railpackVersion": "",
        "dockerBuildCache": False,
        "publishDirectory": "",
        "isStaticSpa": False,
    })


def configure_env(client: Dokploy, application: dict, state: dict) -> None:
    print("aplicando variáveis de ambiente")
    client.mutate("application.saveEnvironment", {
        "applicationId": application["applicationId"],
        "env": build_env(state),
        "buildArgs": f"VERSION={state.get('version', '1.0.0')}",
        "buildSecrets": "",
        "createEnvFile": True,
    })


def configure_mount(client: Dokploy, application: dict) -> None:
    app_id = application["applicationId"]
    mounts = application.get("mounts") or []
    for mount in mounts:
        if mount.get("mountPath") == "/data":
            print("volume /data já configurado:", mount.get("volumeName"))
            return
    volume_name = f"{application.get('appName') or APP_NAME}-data"
    print("criando volume persistente em /data:", volume_name)
    client.mutate("mounts.create", {
        "type": "volume",
        "mountPath": "/data",
        "serviceId": app_id,
        "serviceType": "application",
        "volumeName": volume_name,
    })


def configure_domain(client: Dokploy, application: dict) -> None:
    app_id = application["applicationId"]
    existing = client.query("domain.byApplicationId", {"applicationId": app_id}) or []
    for domain in existing:
        if domain.get("host") == DOMAIN:
            print("domínio já configurado:", domain.get("host"), "https=", domain.get("https"))
            return
    print("criando domínio", DOMAIN, "porta", CONTAINER_PORT)
    client.mutate("domain.create", {
        "host": DOMAIN,
        "applicationId": app_id,
        "port": CONTAINER_PORT,
        "https": True,
        "certificateType": "letsencrypt",
        "path": "/",
        "domainType": "application",
    })


def trigger_deploy(client: Dokploy, application: dict) -> str:
    """Dispara o deploy e devolve o instante do pedido (UTC) para esperar um
    registro de deployment criado depois dele."""
    before = time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime())
    print("disparando deploy…")
    client.mutate("application.deploy", {
        "applicationId": application["applicationId"],
        "title": "deploy woorkspace-whatsapp",
    })
    return before


def wait_deploy(client: Dokploy, application: dict, since: str, timeout_s: int = 1200) -> dict:
    """Espera o deployment criado depois de `since` terminar.

    Não basta olhar o último deployment: o Dokploy pode ter um deploy anterior
    ainda "done", então filtrar por data evita retornar antes do build começar
    (foi a causa de um deploy que parecia pronto e não havia rodado).
    """
    app_id = application["applicationId"]
    started = time.time()
    last_status = None
    while time.time() - started < timeout_s:
        data = client.query("application.one", {"applicationId": app_id})
        deployments = data.get("deployments") or []
        pending = [d for d in deployments if (d.get("createdAt") or "") > since]
        if not pending:
            if last_status != "waiting":
                print("  aguardando o Dokploy registrar o deployment…")
                last_status = "waiting"
            time.sleep(5)
            continue
        latest = max(pending, key=lambda d: d.get("createdAt", ""))
        status = latest.get("status")
        if status != last_status:
            print(f"  deploy status: {status} ({latest.get('createdAt')})")
            last_status = status
        if status in ("done", "error", "cancelled"):
            return data
        time.sleep(5)
    raise SystemExit("timeout esperando o deploy terminar; confira os logs no Dokploy")


def print_status(client: Dokploy, state: dict) -> None:
    if not state.get("application_id"):
        print("sem application registrada; rode `apply` primeiro")
        return
    data = client.query("application.one", {"applicationId": state["application_id"]})
    deployments = sorted(data.get("deployments") or [], key=lambda d: d.get("createdAt", ""), reverse=True)
    summary = {
        "applicationId": data.get("applicationId"),
        "name": data.get("name"),
        "appName": data.get("appName"),
        "sourceType": data.get("sourceType"),
        "buildType": data.get("buildType"),
        "dockerfile": data.get("dockerfile"),
        "customGitUrl": (data.get("customGitUrl") or "").split("@")[-1],
        "customGitBranch": data.get("customGitBranch"),
        "applicationStatus": data.get("applicationStatus"),
        "domains": [d.get("host") for d in (client.query("domain.byApplicationId", {"applicationId": state["application_id"]}) or [])],
        "mounts": [m.get("mountPath") for m in (data.get("mounts") or [])],
        "last_deployments": [
            {"createdAt": d.get("createdAt"), "status": d.get("status"), "title": d.get("title")}
            for d in deployments[:3]
        ],
    }
    print(json.dumps(summary, ensure_ascii=False, indent=2))


# --------------------------------------------------------------------------
# main
# --------------------------------------------------------------------------
def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=["apply", "status", "deploy", "env", "state"])
    parser.add_argument("--no-deploy", action="store_true", help="configura sem disparar deploy")
    args = parser.parse_args()

    client = Dokploy(BASE, EMAIL, PASSWORD)
    state = load_state()
    state["domain"] = DOMAIN
    state["git_url"] = GIT_URL
    state.setdefault("version", "1.0.0")

    # Persiste no estado os segredos de webhook passados por ambiente, para que
    # `env`/`apply` seguintes não os percam (o arquivo é gitignored).
    for env_name, key in (
        ("WOORKSPACE_WHATSAPP_WEBHOOK_URL", "webhook_url"),
        ("WOORKSPACE_WHATSAPP_WEBHOOK_SECRET", "webhook_secret"),
        ("WOORKSPACE_WHATSAPP_WEBHOOK_KEY", "webhook_key"),
        ("WOORKSPACE_WHATSAPP_WEBHOOK_EVENTS", "webhook_events"),
    ):
        value = (os.environ.get(env_name) or "").strip()
        if value:
            state[key] = value

    if args.command == "apply":
        state["api_key"] = ensure_api_key(state)
        project = ensure_project(client, state)
        application = ensure_application(client, project, state)
        configure_source(client, application)
        configure_env(client, application, state)
        application = client.query("application.one", {"applicationId": application["applicationId"]})
        configure_mount(client, application)
        configure_domain(client, application)
        save_state(state)
        if not args.no_deploy:
            since = trigger_deploy(client, application)
            wait_deploy(client, application, since)
        print_status(client, state)
        print("\nAPI key (configure no segredo WHATSAPP_API_KEY da integração):", state["api_key"])
        print("painel do gateway:", f"https://{DOMAIN}/ui")
        return 0

    if args.command == "deploy":
        application = client.query("application.one", {"applicationId": state["application_id"]})
        since = trigger_deploy(client, application)
        wait_deploy(client, application, since)
        print_status(client, state)
        return 0

    if args.command == "env":
        application = client.query("application.one", {"applicationId": state["application_id"]})
        state["api_key"] = ensure_api_key(state)
        configure_env(client, application, state)
        save_state(state)
        print("ambiente atualizado (dispare `deploy` para aplicar)")
        return 0

    if args.command == "status":
        print_status(client, state)
        return 0

    if args.command == "state":
        safe = {k: v for k, v in state.items() if k not in ("webhook_secret", "webhook_key")}
        print(json.dumps(safe, ensure_ascii=False, indent=2))
        return 0

    return 2


if __name__ == "__main__":
    raise SystemExit(main())
