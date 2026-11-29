"""Sonda quais procedures de configuração de Application existem nesta versão.

Somente leitura: payload vazio, o zod responde antes de qualquer escrita.
"""

import json
import os
import sys
import time

import requests

BASE = os.environ.get("DOKPLOY_URL", "http://13.140.236.19:3000").rstrip("/")
EMAIL = os.environ["DOKPLOY_EMAIL"]
PASSWORD = os.environ["DOKPLOY_PASS"]

ROUTES = [
    "application.saveGitProvider",
    "application.saveGithubProvider",
    "application.saveGitlabProvider",
    "application.saveBitbucketProvider",
    "application.saveDockerProvider",
    "application.saveBuildType",
    "application.saveEnvironment",
    "application.update",
    "application.move",
    "mounts.create",
    "mounts.remove",
    "domain.create",
    "domain.update",
    "domain.remove",
    "domain.byApplicationId",
]


def login():
    session = requests.Session()
    for attempt in range(8):
        response = session.post(
            BASE + "/api/auth/sign-in/email",
            json={"email": EMAIL, "password": PASSWORD, "rememberMe": True},
            timeout=30,
        )
        if response.status_code == 200:
            return session
        if response.status_code == 429:
            wait = 20 * (attempt + 1)
            print(f"login 429, aguardando {wait}s", flush=True)
            time.sleep(wait)
            continue
        response.raise_for_status()
    raise SystemExit("login falhou")


SESSION = login()


def post(route, payload):
    return SESSION.post(BASE + "/api/trpc/" + route, json={"json": payload}, timeout=60)


def summarize(route):
    response = post(route, {})
    try:
        data = response.json()
    except Exception:
        print(f"{route}: HTTP {response.status_code} {response.text[:160]}")
        return
    error = data.get("error", {}).get("json", {})
    message = error.get("message", "")
    if "No procedure found" in message:
        print(f"{route}: MISSING")
    elif "Unsupported POST-request" in message:
        print(f"{route}: QUERY-ONLY")
    else:
        print(f"{route}: HTTP {response.status_code} :: {message[:900]}")


if __name__ == "__main__":
    for route in ROUTES if len(sys.argv) == 1 else sys.argv[1:]:
        summarize(route)
