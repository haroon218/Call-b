# Put it on a server

One server with Docker carries everything: PostgreSQL, Asterisk, the Go server and Caddy for HTTPS.

## You need

- Ubuntu 22.04 or newer with a public address, 4 cores, 8 GB memory, and disk for recordings (about 1 MB a minute of talk).
- [Docker](https://docs.docker.com/engine/install/) with Compose 2.17 or newer.
- A domain that points to the server. Browsers give the microphone only to HTTPS pages.

## Open these ports

| Port | For |
|---|---|
| 80, 443 TCP | Web app, API, browser phones |
| 5060 UDP and TCP | Your carrier and desk phones. **Allow only the addresses of your carrier and offices**; scanners try every open SIP port |
| 5061 TCP | Encrypted calls: from carriers with TLS, and WhatsApp calls from Meta. Only when you use them |
| 10000 to 20000 UDP | Audio, and the pages of faxes over the internet (T.38) |

Keep 5432, 8080 and 8088 closed. They listen on 127.0.0.1 only.

## Install

```sh
git clone https://github.com/haroon218/Call-b && git clone https://github.com/haroon218/Call-f
cd Call-b/deploy/docker
EXTERNAL_IP=203.0.113.10 LOCAL_NET=10.0.0.0/8 ./install.sh calls.example.com
```

`EXTERNAL_IP` and `LOCAL_NET` are needed when the server has a private address behind NAT, as on AWS, Google Cloud and Azure. Without them callers hear nothing. The script writes `.env` with new passwords, builds, starts, and asks for the first administrator.

Did it break off, for example because the network was away? Run `./install.sh` again: it goes on where it stopped and still asks for the administrator. To install without questions, set `ADMIN_NAME`, `ADMIN_EMAIL` and `ADMIN_PASSWORD`.

Check the new, still empty system with a real call between two browsers, in call-f: `APP=https://calls.example.com WHO=you@example.com PASS=… node tests/fresh.cjs`. It adds a company to try things; close it afterwards.

**Keep a copy of `.env`.** `SECRET_KEY` encrypts the access keys of your customers. Without it they cannot be read again.

## First steps

1. Platform, Shared trunks: add your carrier. Numbers: add the numbers and give each to a company.
2. Platform, Companies: create a company. Its administrator gets a one-time password.
3. The company adds people, extensions, queues and a call flow, and points a number at the flow.

## WhatsApp calls

Meta sends the calls over an encrypted line to `your-domain:5061`. The certificate is the one that Caddy already has for the panel; a small helper copies it, and Asterisk takes a renewed one without a restart. Open port 5061 TCP, then look at Platform, Encrypted line, and press Test the line. For another name set `SIP_DOMAIN` in `.env` and add that name to the `Caddyfile`, or upload your own certificate on that page.

Each company then switches calls on for its number under WhatsApp calls, Call numbers. Meta asks for a business number that may write to 2,000 people a day or more, and an app that is Live with the webhook field `calls`.

## AI on phone calls

1. Platform, AI services: add a service that answers, one that listens and one that speaks. One service can do all three; Deepgram and ElevenLabs only listen and speak, and are quick enough for calls.
2. Platform, AI settings: choose them, choose a fast model for phone calls, and set the price of one minute.
3. The company adds a phone agent under AI calls, gives it an internal number, and calls it. When it is good enough, point a phone number, a step of a call flow or a queue at it.

Callers wait for every answer, so take services with a data centre near the server. Asterisk and the server exchange the sound on the same machine, no port has to be opened.

## Agents behind strict firewalls

Audio goes directly to the server over UDP. Where offices block that, run a TURN server such as [coturn](https://github.com/coturn/coturn) and fill `TURN_SERVER`, `TURN_USER` and `TURN_PASSWORD` in `.env`, then `docker compose up -d`. If you offer calls from websites, use `TURN_SECRET` instead of a name and a password: start coturn with `use-auth-secret` and the same `static-auth-secret`, and every caller gets a sign-in of their own that ends after twelve hours. A fixed password would be visible to every visitor.

## Meta, Shopify and WooCommerce

Each company connects its own accounts under Integrations. The page shows the webhook address and the values to paste. A Meta app must pass App Review for the permissions it uses before other people's pages and numbers work.

**Magento 2 and Adobe Commerce.** In the admin open System, Integrations and add one with access to Sales, Catalog, Stores and, for coupons, Marketing. Activate it and enter the four values, with colons between, under Online shops (orders to confirm) or Chat shops (products). New orders are fetched every few minutes, so the shop needs no extension.

**Daraz.** Make an app at open.daraz.com with the callback address that the panel shows (`https://YOUR-DOMAIN/hooks/daraz`), enter its key and secret, and sign in with the seller account. Daraz hides the phone numbers of some buyers; those orders cannot be called and are counted in the panel. Daraz takes no orders from outside, so chats send the link of the product.

## Update

```sh
(cd Call-b && git pull); (cd Call-f && git pull); Call-b/deploy/docker/install.sh
```

Changes to the database run by themselves. Running calls end when Asterisk restarts, so update when it is quiet.

## Back up and restore

`deploy/docker/backup.sh /backups` saves the database, recordings and `.env`. Run it every night with cron, and copy the folder to another place. Delete old copies, for example after 30 days: they still hold the people who asked you to delete them since.

```sh
cp /backups/switchyard-…/env .env     # in deploy/docker, images built
docker compose up -d --wait db && docker compose run --rm migrate   # makes the database users
docker compose exec -T db psql -U sy_owner postgres -c 'drop database switchyard' -c 'create database switchyard'
docker compose exec -T db pg_restore -U sy_owner -d switchyard < /backups/switchyard-…/database.dump
docker compose up -d --wait server asterisk && docker compose up -d caddy
docker compose exec -T server tar -C /data -xf - < /backups/switchyard-…/media.tar
```

## Watch it

`https://your-domain/healthz` answers `{"ok":true,"asterisk":true}`. Logs: `docker compose logs -f server asterisk`.

## Own address of a company

With a plan that has it, a company enters its own address under Company, Your brand, for example `crm.example.com`, and adds a CNAME record that points to your domain. Caddy makes the certificate at the first visit. It asks the panel first, so nobody else can make it fetch certificates. If you put another proxy in front, let it pass every host name on and keep the `Host` header.

## Another proxy in front

Caddy needs nothing more. With nginx or a content network in front, do not buffer `/c/*/live` (the open line of the website chat) and allow it to stay open for some minutes: `proxy_buffering off; proxy_read_timeout 600s;`. The address of the visitor has to arrive in `X-Forwarded-For`.
