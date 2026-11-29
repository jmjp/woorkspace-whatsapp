"""Aplica a identidade visual e os nomes finais ao manifesto gerado pelo importador.

O manifesto base é gerado pelo próprio módulo de integrações do woorkspace
(`openapi-check`), o que garante que o resultado passa pelo lint do domínio.
Este script só ajusta metadados que o OpenAPI não expressa (cor da marca, nome
do segredo, descrição curta) e grava o arquivo final.

Uso:
    python ops/build_integration_manifest.py <manifesto_gerado> <manifesto_final>
"""

import json
import sys

DESCRIPTION = (
    "Gateway WhatsApp próprio do woorkspace, construído sobre whatsmeow "
    "(WhatsApp Web multidispositivo). Envie lembretes, cobranças, links e "
    "mídia pela automação; receba mensagens por webhook. Pareie o número uma "
    "única vez em /ui e configure a API key como segredo da integração."
)

# Timeout do runner (o guard de egresso do woorkspace corta em 15 s) e limite de
# chamadas por minuto por operação. O importador do OpenAPI não expressa isso no
# documento (os timeouts ficam em 8 s), por isso o manifesto final ajusta aqui.
OPERATION_POLICY = {
    "send_text": {"timeout_ms": 10000, "rate_limit_per_min": 60},
    "send_link": {"timeout_ms": 10000, "rate_limit_per_min": 60},
    "send_media": {"timeout_ms": 15000, "rate_limit_per_min": 20},
    "send_bulk": {"timeout_ms": 15000, "rate_limit_per_min": 6},
    "check_number": {"timeout_ms": 10000, "rate_limit_per_min": 60},
    "get_message": {"timeout_ms": 8000, "rate_limit_per_min": 120},
    "list_inbox": {"timeout_ms": 10000, "rate_limit_per_min": 120},
    "get_status": {"timeout_ms": 8000, "rate_limit_per_min": 30},
    "get_pairing": {"timeout_ms": 8000, "rate_limit_per_min": 10},
    "start_pairing": {"timeout_ms": 8000, "rate_limit_per_min": 3},
    "test_webhook": {"timeout_ms": 8000, "rate_limit_per_min": 5},
}


def main() -> int:
    if len(sys.argv) != 3:
        print(__doc__, file=sys.stderr)
        return 2
    source, target = sys.argv[1], sys.argv[2]
    with open(source, encoding="utf-8") as handle:
        manifest = json.load(handle)

    manifest["description"] = DESCRIPTION
    manifest.setdefault("brand", {})["color"] = "#25D366"
    manifest["brand"]["license"] = "own"
    manifest["brand"]["homepage"] = "https://woorkspace.com.br"

    secrets = manifest.get("auth", {}).get("secrets") or []
    if len(secrets) == 1:
        secrets[0]["name"] = "WHATSAPP_API_KEY"
        secrets[0]["label"] = "API key do gateway (X-API-Key)"
        secrets[0]["required"] = True
    manifest["auth"]["secrets"] = secrets

    for operation in manifest.get("operations", []):
        policy = OPERATION_POLICY.get(operation.get("id"))
        if not policy:
            continue
        operation.update(policy)

    with open(target, "w", encoding="utf-8") as handle:
        json.dump(manifest, handle, ensure_ascii=False, indent=2)
        handle.write("\n")
    print("manifesto final:", target, "operações:", len(manifest.get("operations", [])))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
