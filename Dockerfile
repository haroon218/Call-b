# Built with deploy/docker/compose.yml, which passes the frontend repository as the context "web".
FROM node:24-slim AS site
WORKDIR /web
COPY --from=web package.json package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY --from=web . .
RUN npm run build

FROM golang:1.27-bookworm AS app
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /switchyard ./cmd/switchyard

FROM ubuntu:24.04 AS server
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata espeak-ng ffmpeg poppler-utils curl && rm -rf /var/lib/apt/lists/*
RUN useradd -r -u 10001 -g 0 -d /data switchyard && mkdir -p /data/sounds /data/recording && chown -R 10001:0 /data
COPY --from=app /switchyard /usr/local/bin/switchyard
COPY --from=site /web/dist/call-f/browser /srv/web
ENV STATIC_DIR=/srv/web SOUNDS_DIR=/data/sounds RECORDINGS_DIR=/data/recording
USER 10001
ENTRYPOINT ["switchyard"]
CMD ["serve"]
