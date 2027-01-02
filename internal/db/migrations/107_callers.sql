-- Numbers that call much are marked as spam, and people stop answering them. Such a number rests, and another takes over.
CREATE TABLE caller_rules (
  company_id bigint PRIMARY KEY REFERENCES companies ON DELETE CASCADE,
  enabled boolean NOT NULL DEFAULT false,
  days int NOT NULL DEFAULT 7,             -- how far back the calls of a number count
  min_calls int NOT NULL DEFAULT 50,       -- before that nothing can be said about a number
  low int NOT NULL DEFAULT 10,             -- rests when fewer percent are answered; 0: does not count
  fall int NOT NULL DEFAULT 40,            -- rests when the share is so many percent lower than in the month before; 0: does not count
  short int NOT NULL DEFAULT 50,           -- rests when so many percent of the people hang up at once; 0: does not count
  rest_days int NOT NULL DEFAULT 7,
  longer boolean NOT NULL DEFAULT true,    -- each further rest within 90 days is twice as long
  day_calls int NOT NULL DEFAULT 0,        -- most calls a day with one number; 0: no limit
  warm boolean NOT NULL DEFAULT false,     -- new and rested numbers start slowly
  warm_calls int NOT NULL DEFAULT 30,      -- calls on the first day; as many more on each day after
  none text NOT NULL DEFAULT 'go' CHECK (none IN ('go','wait')),
  updated_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE caller_states (
  company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE, number text NOT NULL,
  state text NOT NULL DEFAULT 'ok' CHECK (state IN ('ok','rest','keep','off')),  -- keep: never rests by itself; off: makes no automatic calls
  until timestamptz, why text NOT NULL DEFAULT '', by_user bigint REFERENCES users ON DELETE SET NULL,
  day_calls int, warm_from date,
  since timestamptz NOT NULL DEFAULT now(),  -- of this state
  fresh_at timestamptz,                      -- the last rest ended here: calls before it do not count anymore
  PRIMARY KEY (company_id, number));
CREATE INDEX ON caller_states(until) WHERE state='rest';
CREATE TABLE caller_rests (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE, number text NOT NULL,
  began_at timestamptz NOT NULL DEFAULT now(), until timestamptz NOT NULL, ended_at timestamptz,
  why text NOT NULL, calls int NOT NULL DEFAULT 0, rate numeric(5,1), rate_before numeric(5,1), short numeric(5,1),
  by_user bigint REFERENCES users ON DELETE SET NULL);
CREATE INDEX ON caller_rests(company_id, number, began_at DESC);
CREATE INDEX calls_caller ON calls(company_id, from_number, started_at) WHERE direction='outbound';
