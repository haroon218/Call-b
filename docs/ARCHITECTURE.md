# Architecture

## Processes
| Process | Job |
|---|---|
| `switchyard serve` (Go) | API, live events, call engine, dialer, robo calls, Meta and webhook workers, serves the Angular build |
| PostgreSQL | All data, including Asterisk's configuration |
| Asterisk 20 | SIP, WebRTC, media, recording. Holds no business logic |

One engine process controls one Asterisk server. The API part keeps no state between requests.

## Go packages
| Package | Contents |
|---|---|
| `config` | Settings from environment variables |
| `secure` | Argon2id, AES-GCM, tokens, HMAC, TOTP |
| `db` | Migrations, two pools (tenant with row-level security, system), JSON helpers |
| `provision` | Writes `ps_*` rows and static Asterisk settings |
| `ari` | ARI REST and WebSocket client |
| `pbx` | Call engine: legs, conversation loop, queues, agents, monitor, dialer, order calls |
| `flow` | Call flow graph, checks and runner. Knows nothing about Asterisk, so it can be simulated |
| `tts` | Text to speech with disk cache, audio conversion |
| `meta` | Graph API client, webhooks, inbox, templates, broadcasts, ads |
| `ai` | AI services: the Claude Messages API and the format of OpenAI that most others share, with tools, passages, a limit of steps, listening and speaking |
| `hub` | WebSocket fan-out with permission filter |
| `api` | HTTP routes, permissions, generic resources, platform admin, public API |

## A call in the engine
Each call has one goroutine that reads like the call itself: route → flow → queue → talk → end.
Each channel is a `Leg` whose context ends at hangup, so every wait stops at once when somebody leaves.

```
Asterisk channel ─StasisStart─▶ onStart ─▶ fromTrunk / fromExtension
   number → company → route(Dest)
      flow      → flow.Run with the call as IO
      queue     → waiting list → dispatcher picks agents → ring → talk
      extension → ring → talk, else voicemail
      number    → route → trunk → talk
      park      → wait for pickup, else ring back
   talk: bridge + recording; one loop handles hold, blind and attended transfer, conference, park, barge, hangup
```
A transfer is a value (`moved{Dest}`) returned from `talk`. The route loop then continues with the new destination, so every
kind of transfer works to every kind of destination.

## Monitoring
| Mode | How |
|---|---|
| Listen | Snoop on the agent channel (`spy=both`), bridged with the supervisor |
| Whisper | Same, with `whisper=out`: only the agent hears the supervisor |
| Barge | The supervisor joins the call bridge |

## Tenancy
- `company_id` on every tenant table, with row-level security for the API's database role.
- SIP names carry the company: `c<company>x<extension>`, trunks are `t<id>`.
- An inbound call belongs to the company that owns the dialed number on the trunk it arrived on.
- Super admin opens a company with `X-Company`; this is written to that company's audit log.

## Live updates
`/api/ws` sends `call`, `call_end`, `agent`, `floor`, `message` and `notice` events. The access token is the first message, never in the URL.
The live floor is a full snapshot, sent at most once a second and only when something changed.

## AI answers
1. A message arrives at `/hooks/meta/{id}` and its signature is checked. Automatic answers go first.
2. The AI agent for the account waits a few seconds for more messages, then takes the conversation, so only one answer is written.
3. The knowledge base is searched in the database (full text, folders of the agent) and the passages go along with the question. The AI can search again, look up orders, save details, or hand over.
4. The answer is only sent if no person was faster and the 24-hour window is open. Each run is kept in `ai_runs` with tokens and price.

## Other systems
- `/v1` takes an API key with rights for each part. A key works only for modules the company has. `Idempotency-Key` makes repeated requests safe.
- The panel guide and `/v1/openapi.json` come from the same list in `apidocs.go`; a test fails when a route is missing there.
- Events go to `webhooks`, signed, with retries. A subscription made with a key ends when the receiver answers 410.
- `/v1/feeds/{token}.csv` gives one list to whoever has the address. A new address ends the old one.
