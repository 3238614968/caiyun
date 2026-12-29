#!/usr/bin/env python3
"""Fail CI when release/process hardening invariants drift."""
from __future__ import annotations

from pathlib import Path


ROOT = Path(__file__).resolve().parent.parent


def read(relative: str) -> str:
    return (ROOT / relative).read_text(encoding="utf-8")


def require(content: str, token: str, location: str) -> None:
    if token not in content:
        raise SystemExit(f"{location} is missing required token: {token}")


def main() -> int:
    nginx = read("nginx-server.conf")
    for token in (
        "(?:logs|backups|bin|migrations|release)",
        "caiyun(?:-(?:api|worker))?-linux",
        "root /www/wwwroot/caiyun/dist",
        ".(?:sql|bak|dump|tar|tgz|gz|zip|7z|rar|xz|bz2|zst|json|db|sqlite|pem|key|crt|ya?ml|conf|service|sh|ps1|md|sig)",
    ):
        require(nginx, token, "nginx static artifact deny rules")

    compose = read("docker-compose.yml")
    for token in ("backend-api:", "stop_grace_period: 60s", "backend-worker:", "stop_grace_period: 75s"):
        require(compose, token, "Compose graceful shutdown")
    require(compose, 'TASK_CONFIG_SYNC_ON_STARTUP: "false"', "Compose release write gate")
    require(compose, 'TASK_QUEUE_BACKEND: ${TASK_QUEUE_BACKEND:-streams}', "Compose Streams queue default")
    require(compose, 'FIELD_CRYPTO_ALLOW_LEGACY_NO_AAD: ${FIELD_CRYPTO_ALLOW_LEGACY_NO_AAD:-false}', "Compose AAD cutover default")
    require(compose, 'REVERSE_PROXY_REQUIRED: "true"', "Compose proxy trust startup gate")
    require(compose, 'TRUSTED_PROXIES: ${TRUSTED_PROXIES:-${CAIYUN_FRONTEND_IP:-172.30.139.10}}', "Compose frontend proxy identity")
    require(compose, 'ipv4_address: ${CAIYUN_FRONTEND_IP:-172.30.139.10}', "Compose stable frontend address")
    for dockerignore in (".dockerignore", "backend/.dockerignore"):
        ignored = set(read(dockerignore).splitlines())
        if not {".env", ".env.*", ".local/"}.issubset(ignored):
            raise SystemExit(f"{dockerignore} must exclude private environment and local artifacts")
    exchange_template = read("docker-compose.exchange-template.yml")
    for token in (
        "CAIYUN_EXCHANGE_DEVICE_TEMPLATE_HOST_FILE:?",
        "target: /run/caiyun/exchange-device-template.json",
        "read_only: true",
        "create_host_path: false",
        "CAIYUN_EXCHANGE_SESSION_MODE: template",
        "CAIYUN_EXCHANGE_SLIDE_SOLVER: builtin",
        "backend-api:",
        "backend-worker:",
    ):
        require(exchange_template, token, "Compose private exchange template mount")
    ghcr = read("docker-compose.ghcr.yml")
    for token in ("backend-api:", "backend-worker:", "backend-migrate:", "backend-admin-init:", "frontend:", "CAIYUN_IMAGE_TAG:-v1.1.4"):
        require(ghcr, token, "Compose versioned GHCR images")
    for dockerfile in ("backend/Dockerfile", "frontend/Dockerfile"):
        for label in ("org.opencontainers.image.source", "org.opencontainers.image.version", "org.opencontainers.image.revision", "org.opencontainers.image.documentation"):
            require(read(dockerfile), label, "OCI package metadata")
    for packager in ("scripts/package-release.sh", "scripts/package-release.ps1", "scripts/release-smoke-test.ps1"):
        for artifact in ("docker-compose.ghcr.yml", "docker-compose.exchange-template.yml", "EXCHANGE_HTTP.md", "exchange.env.example", "CHANGELOG.md"):
            require(read(packager), artifact, "release exchange deployment artifacts")
    k8s = read("k8s/caiyun.yaml")
    for token in ('REVERSE_PROXY_REQUIRED: "true"', 'TRUSTED_PROXIES: ""', 'name: backend-api-ingress', 'key: TRUSTED_PROXIES'):
        require(k8s, token, "Kubernetes proxy trust")
    require(read("scripts/deploy-k8s.sh"), "configure_proxy_trust.py", "Kubernetes proxy trust render gate")
    require(read("frontend/nginx.conf"), "real_ip_recursive on", "Nginx proxy chain")

    for path, token in (
        ("deploy/systemd/caiyun-api.service", "TimeoutStopSec=60s"),
        ("deploy/systemd/caiyun-worker.service", "TimeoutStopSec=75s"),
    ):
        require(read(path), token, path)

    archive = read("scripts/archive-history.sh")
    if "INSERT IGNORE INTO" in archive:
        raise SystemExit("archive script must not silently ignore copy conflicts")
    for token in ("MYSQL_PWD=", "START TRANSACTION", "SELECT ROW_COUNT(); COMMIT;"):
        require(archive, token, "archive script")

    migrator = read("backend/internal/app/migrator/run.go")
    require(migrator, "shouldSyncTaskConfig(*validateOnly, *skipTaskConfigSync)", "migrator validate-only gate")

    archive_repo = read("backend/internal/repository/history_archive_repo.go")
    if "INSERT IGNORE INTO" in archive_repo:
        raise SystemExit("archive repository must not silently ignore copy conflicts")

    rules = read("deploy/monitoring/prometheus-rules.yml")
    require(rules, 'caiyun_worker_up{job="caiyun-worker"} == 1', "Worker heartbeat alert scope")
    require(rules, 'absent(caiyun_worker_up{job="caiyun-worker"})', "Worker absence alert")

    print("deployment hardening invariants valid")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
