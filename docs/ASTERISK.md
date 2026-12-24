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
| Music on hold | `musiconhold`, `musiconhold_entry` | After "Reload" |
| CDR, CEL, registered devices | `cdr`, `cel`, `ps_contacts` | Written by Asterisk |

The ARI login and HTTP address are also read from the database, but always follow the environment variables, because the API needs them.

## Dialplan
Only three contexts: `from-trunk`, `from-extension` (both hand the call to the engine) and `amd` (answering machine detection).
IVRs, queues, routes and hours are application data, not dialplan.

## Passwords
- Extensions: only the digest hash is in `ps_auths`. Browser phones get a new password at every sign-in.
- Trunks: Asterisk needs the real password to register, so `ps_auths` holds it. Only Asterisk's database role and the engine can read it.
