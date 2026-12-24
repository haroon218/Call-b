FROM ubuntu:24.04
RUN apt-get update && apt-get install -y --no-install-recommends asterisk asterisk-modules asterisk-core-sounds-en-gsm asterisk-moh-opsound-gsm odbc-postgresql unixodbc ca-certificates curl && rm -rf /var/lib/apt/lists/*
RUN useradd -r -u 10001 -g 0 -d /data switchyard && mkdir -p /var/lib/asterisk/keys /etc/switchyard /run/switchyard /data/sounds /data/recording && chown -R 10001:0 /etc/switchyard /run/switchyard /data /var/lib/asterisk
COPY deploy/asterisk /opt/switchyard/deploy/asterisk
COPY scripts/render-asterisk.sh /opt/switchyard/scripts/
COPY deploy/docker/asterisk-start.sh /usr/local/bin/asterisk-start
USER 10001
HEALTHCHECK --interval=15s --timeout=5s --start-period=30s CMD asterisk -C /etc/switchyard/asterisk.conf -rx 'core show uptime' || exit 1
ENTRYPOINT ["asterisk-start"]
