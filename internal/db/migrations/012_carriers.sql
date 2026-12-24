-- Who may use a carrier of the platform, and how each carrier wants to see numbers.
ALTER TABLE trunks ADD COLUMN everyone boolean NOT NULL DEFAULT true;
ALTER TABLE trunks ADD COLUMN number_format text NOT NULL DEFAULT 'as_dialed' CHECK (number_format IN ('as_dialed','plus','digits','double_zero','national'));
ALTER TABLE trunks ADD COLUMN country_code text NOT NULL DEFAULT '' CHECK (country_code ~ '^[0-9]{0,4}$');
ALTER TABLE trunks ADD COLUMN tech_prefix text NOT NULL DEFAULT '' CHECK (tech_prefix ~ '^[0-9*#]{0,12}$');
CREATE TABLE trunk_companies (
  trunk_id bigint NOT NULL REFERENCES trunks(id) ON DELETE CASCADE, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, PRIMARY KEY (trunk_id,company_id)
);
CREATE INDEX ON trunk_companies(company_id);
-- Rules of the platform by the first digits of the full number. The longest prefix wins, and a rule for one company beats the same rule for all.
CREATE TABLE prefixes (
  id bigserial PRIMARY KEY, company_id bigint REFERENCES companies(id) ON DELETE CASCADE, prefix text NOT NULL DEFAULT '' CHECK (prefix ~ '^[0-9]{0,15}$'), name text NOT NULL DEFAULT '',
  action text NOT NULL DEFAULT 'route' CHECK (action IN ('route','block','allow')), trunk_id bigint REFERENCES trunks(id) ON DELETE CASCADE, strip_digits int NOT NULL DEFAULT 0 CHECK (strip_digits BETWEEN 0 AND 15),
  prepend text NOT NULL DEFAULT '' CHECK (prepend ~ '^[+0-9*#]{0,15}$'), priority int NOT NULL DEFAULT 10, enabled boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now(), CHECK ((action='route') = (trunk_id IS NOT NULL))
);
CREATE INDEX ON prefixes(prefix);
