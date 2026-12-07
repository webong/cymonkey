# Test-only Linux engine environment. This is not product topology.
FROM golang:1.26-bookworm AS builder

WORKDIR /src
COPY go.mod go.sum ./
COPY res/jangolova/go.mod res/jangolova/go.sum ./res/jangolova/
RUN go mod download
COPY src ./src
COPY res/jangolova ./res/jangolova
RUN mkdir -p /out \
  && go build -o /out/cymy ./src

FROM node:22-bookworm

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update \
  && apt-get install -y --no-install-recommends \
    ca-certificates \
    chromium \
    curl \
    firefox-esr \
    fonts-liberation \
    webkit2gtk-driver \
    xvfb \
  && rm -rf /var/lib/apt/lists/*

WORKDIR /app
COPY package.json package-lock.json ./
RUN npm ci --omit=dev
COPY tests ./tests
COPY scripts ./scripts
COPY --from=builder /out/cymy /app/bin/cymy
RUN sh scripts/install-ext-plugin-library.sh /app/bin/ext-lib
RUN chmod +x tests/docker/*.sh scripts/browser-worker.mjs

ENTRYPOINT ["tests/docker/entrypoint.sh"]
