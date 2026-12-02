# linux/amd64 only (Ryzen host). On an arm Mac: docker build --platform linux/amd64 .

# Stage 1: ryzenadj from source on Debian trixie, so glibc and libpci3 match
# Proxmox 9 and the binary can be placed on the host next to the service.
FROM debian:trixie AS ryzenadj
ARG RYZENADJ_VERSION=v0.19.0
RUN apt-get update \
 && apt-get install -y --no-install-recommends build-essential cmake pkg-config libpci-dev git ca-certificates \
 && rm -rf /var/lib/apt/lists/*
RUN git clone --depth 1 --branch "${RYZENADJ_VERSION}" https://github.com/FlyGoat/RyzenAdj.git /src
WORKDIR /src/build
RUN cmake -DCMAKE_BUILD_TYPE=Release .. \
 && make -j"$(nproc)" \
 && strip ryzenadj \
 && ldd ryzenadj \
 && install -D -m 0755 ryzenadj /out/ryzenadj

# Stage 2: frontend (web/, React + Vite). The output is platform-independent, so this
# stage runs on the build platform without amd64 emulation. Only BuildKit sets
# BUILDPLATFORM; the classic builder (plain docker.io, DOCKER_BUILDKIT=0) leaves it empty,
# which breaks FROM parsing, hence the linux/amd64 fallback.
FROM --platform=${BUILDPLATFORM:-linux/amd64} node:22-bookworm-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
# Vite writes to ../internal/web/dist/app, i.e. /src/internal/web/dist/app.
RUN npm run build

# Stage 3: Go. Tests run inside the build (a failing test fails the image), then the
# binary is built with the embedded frontend.
FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum* ./
COPY . .
COPY --from=web /src/internal/web/dist/app ./internal/web/dist/app
RUN CGO_ENABLED=0 go vet ./... && CGO_ENABLED=0 go test ./...
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags='-s -w' -o /dist/ryzen-admin-linux-amd64 .
COPY --from=ryzenadj /out/ryzenadj /dist/ryzenadj

# Stage 4: artifacts only, for native install (CI extracts /dist from here).
FROM debian:trixie-slim AS artifacts
COPY --from=build /dist/ /dist/

# Stage 5: runtime (the default target; CI pushes it to the registry).
# stress-ng is the second benchmark load (the built-in one works without it).
FROM debian:trixie-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends libpci3 stress-ng \
 && rm -rf /var/lib/apt/lists/* \
 && stress-ng --version
COPY --from=build /dist/ryzen-admin-linux-amd64 /usr/local/bin/ryzen-admin
COPY --from=build /dist/ryzenadj /usr/local/bin/ryzenadj
# Without DATA_DIR, state.json would land next to the binary in /usr/local/bin.
ENV ADDR=:3007 \
    DATA_DIR=/data \
    RYZENADJ_PATH=/usr/local/bin/ryzenadj
VOLUME ["/data"]
EXPOSE 3007
ENTRYPOINT ["/usr/local/bin/ryzen-admin"]
