-- Encrypted carrier lines, and recordings that pause while card details are said.
ALTER TABLE trunks ADD COLUMN media text NOT NULL DEFAULT 'plain' CHECK (media IN ('plain','srtp_maybe','srtp_only')), ADD COLUMN ca text NOT NULL DEFAULT '',
  ADD COLUMN tls_ok boolean, ADD COLUMN tls_problem text NOT NULL DEFAULT '', ADD COLUMN tls_issuer text NOT NULL DEFAULT '', ADD COLUMN tls_until timestamptz, ADD COLUMN tls_at timestamptz;
COMMENT ON COLUMN trunks.ca IS 'The authority behind the certificate of the provider, when it is not a public one. Only this line trusts it.';
ALTER TABLE calls ADD COLUMN secure text NOT NULL DEFAULT '' CHECK (secure IN ('','line','both'));
COMMENT ON COLUMN calls.secure IS 'line: the signalling with the carrier was encrypted. both: the sound too.';
UPDATE ps_transports SET allow_wildcard_certs='yes' WHERE id='transport-tls';
-- A semicolon in a value from the database starts a new value for Asterisk, so lines over TCP lost half of their address.
UPDATE ps_aors SET contact=replace(contact,';','^3B') WHERE id ~ '^t[0-9]+$' AND contact LIKE '%;transport=%';
UPDATE ps_registrations SET server_uri=replace(server_uri,';','^3B') WHERE server_uri LIKE '%;transport=%';

CREATE TABLE recording_rules (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, pause boolean NOT NULL DEFAULT true, stop boolean NOT NULL DEFAULT true,
  max_seconds int NOT NULL DEFAULT 120 CHECK (max_seconds BETWEEN 15 AND 900), quiet boolean NOT NULL DEFAULT true, card_fields boolean NOT NULL DEFAULT true, pages text[] NOT NULL DEFAULT '{}'
);
COMMENT ON TABLE recording_rules IS 'pause: agents may pause. stop: agents may stop a recording for good. quiet: people who listen in hear nothing during a pause. card_fields, pages: the dialer in other websites pauses by itself.';
CREATE TABLE recording_pauses (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, call_id bigint NOT NULL REFERENCES calls(id) ON DELETE CASCADE,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, how text NOT NULL DEFAULT 'button' CHECK (how IN ('button','keys','page','api')), started_at timestamptz NOT NULL, ended_at timestamptz,
  ended_by text NOT NULL DEFAULT '' CHECK (ended_by IN ('','person','page','limit','call','api','stop'))
);
CREATE INDEX ON recording_pauses(company_id,started_at DESC); CREATE INDEX ON recording_pauses(call_id);
ALTER TABLE recordings ADD COLUMN gaps jsonb NOT NULL DEFAULT '[]';
COMMENT ON COLUMN recordings.gaps IS 'Silent parts: [from second, to second, pause or number].';
ALTER TABLE call_text_setup ADD COLUMN silence_numbers boolean NOT NULL DEFAULT false;
