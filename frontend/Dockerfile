# Generate the ignored frontend contract inside the Docker build. The build
# context is the repository root so a clean checkout does not depend on a
# developer/CI host having Python or a stale generated file.
FROM python:3.13-alpine AS contracts

WORKDIR /src
COPY backend ./backend
COPY scripts ./scripts

RUN python scripts/generate-openapi-local.py \
 && python scripts/generate-asyncapi-local.py \
 && python scripts/generate-api-client-types.py

FROM node:20-alpine AS builder

WORKDIR /app

COPY frontend/package*.json ./
RUN npm ci

COPY frontend/ .
COPY --from=contracts /src/frontend/src/api/generated ./src/api/generated

RUN npm run build --ignore-scripts && npm run bundle:budget

FROM nginxinc/nginx-unprivileged:1.27-alpine

ARG VERSION=dev
ARG COMMIT=unknown
LABEL org.opencontainers.image.title="caiyun-frontend" \
      org.opencontainers.image.description="移动云盘 Vue 3 管理前端：多账号任务、定时抢兑和实时状态" \
      org.opencontainers.image.source="https://github.com/3238614968/caiyun" \
      org.opencontainers.image.documentation="https://github.com/3238614968/caiyun/blob/master/README.md" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.revision="${COMMIT}"

COPY frontend/nginx.conf /etc/nginx/conf.d/default.conf
COPY --chmod=755 frontend/docker-entrypoint-trust.sh /docker-entrypoint.d/15-caiyun-trusted-proxies.sh
COPY --from=builder /app/dist /usr/share/nginx/html

EXPOSE 8080

CMD ["nginx", "-g", "daemon off;"]
