# Asterisk from the database

## Files that remain
`asterisk.conf` (paths), `modules.conf`, `res_odbc.conf` + `odbc.ini` (database login), `extconfig.conf` and `sorcery.conf`
(which table holds what), `logger.conf`. They are read before the database is reachable, so they cannot live in it.
`scripts/render-asterisk.sh` writes them.

## In the database, editable in the panel (Platform → Asterisk)
| What | Table | Takes effect |
|---|---|---|
| Endpoints, auths, AORs, IP identification, domain aliases | `ps_*` | At the next call or registration |
| Trunk registrations | `ps_registrations` | After reload (automatic when a trunk is saved) |
| Transports | `ps_transports` | After an Asterisk restart (a PJSIP limit) |
| Dialplan, RTP, CDR, CEL, AMD, PJSIP global | `ast_config_static` | After "Reload" |
| Music on hold | `musiconhold`, `musiconhold_entry` | At once, for the next call |
| Queues, their agents and level rules | `ast_queues`, `ast_queue_members`, `ast_queue_rules` (views of `queues` and `queue_members`) | With the next caller, or at once when the panel saves (AMI) |
| CDR, CEL, queue log, registered devices | `cdr`, `cel`, `queue_log`, `ps_contacts` | Written by Asterisk |

The ARI login and HTTP address are also read from the database, but always follow the environment variables, because the API needs them.

## Dialplan
Five contexts: `from-trunk`, `from-extension` (both hand the call to the engine), `amd` (answering machine detection),
`sy-queue` (runs `Queue()` for a waiting caller) and `sy-agent` (hands the agent that the queue chose to the engine).
IVRs, routes and hours are application data, not dialplan.

## Queues
Queues are native: `app_queue`. Asterisk plays the music, tells place and waiting time, repeats messages, keeps the order,
chooses the agent (all its strategies, penalties as levels, weights, rules that widen the levels), counts, and writes `queue_log`.

```
caller ── wait bridge ── stand-in ── Queue(q7) ── Local/a00000012@sy-agent ── engine rings the phones of agent 12
```

ARI cannot run `Queue()` on a channel and keep control of it. So a small Local channel takes the caller's place in the queue.
When Asterisk picked an agent, its call arrives at the engine, which rings the browser, desk phone or mobile of that person and then
connects the caller and the agent in a bridge of its own. The two silent halves stay until the conversation ends, so Asterisk's talk time,
"last call" and "in call" are true. An agent's state comes from the engine as a device state (`Stasis:agent-12`), not from the phone.

| What happens in the panel | What Asterisk gets |
|---|---|
| Break, end of a break | AMI `QueuePause` with the reason |
| Priority, serve next, up and down | AMI `QueueChangePriorityCaller` |
| Move to another queue, call back, given to one agent, time is over | AMI `QueueWithdrawCaller` with the reason, so nobody counts as "gave up" |
| Queue, agents or levels saved | AMI `QueueSummary` for this queue (makes it read the table) and `QueueReload` for rules |
| Platform → Live queues | AMI `QueueStatus`, `QueueReset`, `QueueReload` |
| Midnight of the company | AMI `QueueReset`, so "fewest calls" means today |

The AMI login may only do `system,reporting,agent`: no `Originate`, no `Command`, no dialplan, no configuration.

### Known issues, and what the system does about them
| Issue | Here |
|---|---|
| Members from the database become `Invalid` or keep a wrong state when the phone was unknown at load ([1](https://community.asterisk.org/t/97092), [2](https://community.asterisk.org/t/81325)) | The state never comes from the phone. The engine sends it, repeats all of them after a restart, and Phone health compares both |
| Members stay "In use" after parking or a transfer ([3](https://community.asterisk.org/t/71172)) | The state follows the agent, not the channel. After a transfer the agent is free at once |
| `ringinuse=no` is ignored for members from the database ([4](https://community.asterisk.org/t/68809)) | Set per member, and the engine refuses a second call for someone who is busy |
| A queue in memory cannot change to the order `linear` | Such a queue has a second name (`q7l`), so it is a new queue for Asterisk |
| `leastrecent` rings the same person again and again when they do not answer | They are passed over once, and go on a break after as many missed calls as the queue allows |
| `QueueChangePriorityCaller` in 20.6 keeps a reference to the queue each time | A few bytes until the next restart. Update Asterisk when you can |
| `Originate` over AMI can write files ([CVE-2024-42365](https://nvd.nist.gov/vuln/detail/CVE-2024-42365), fixed in 18.24.2, 20.9.2, 21.4.2) | The AMI login has no right to originate, and is reachable on 127.0.0.1 only |
| ARI cannot steer `Queue()` ([5](https://community.asterisk.org/t/79157)) | The stand-in above |

## Hold music
- Every list of music on the page Hold music is a class of its own in `musiconhold`, named `m<id>`, with its files in order in `musiconhold_entry`. One of them is the main one of the company.
- A queue can have its own list, or let callers hear the ringing tone. The native queue gets the class through `queues.musicclass`; a caller on hold keeps the music of the queue.
- `moh show classes` lists classes from the database only while somebody hears them. That is normal for realtime. The log at verbose 3 shows which class a call gets; `tests/native.py music` checks it with real calls in the queue and on hold.

## Robo calls
- Campaigns under Marketing are dialled over ARI like confirmation calls and leave a fifth of the lines, at least one, for people. The limit for one hour counts every call that was started.
- A key can save an answer, add a tag, send a text, connect a queue, say the text again, or put the number on the do-not-call list. A call can also run through a call flow.
- An answering machine is recognised with `AMD`; the call hangs up and tries again later, or leaves a message after the tone.

## Passwords
- Extensions: only the digest hash is in `ps_auths`. Browser phones get a new password at every sign-in.
- Trunks: Asterisk needs the real password to register, so `ps_auths` holds it. Only Asterisk's database role and the engine can read it.
