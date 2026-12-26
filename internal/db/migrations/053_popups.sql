-- Pop-ups, slide-ins and bars on the websites of a company.
CREATE TABLE site_boxes (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, site_id bigint NOT NULL REFERENCES sites(id) ON DELETE CASCADE, name text NOT NULL,
  kind text NOT NULL DEFAULT 'middle' CHECK (kind IN ('middle','corner','top','bottom')), form_id bigint REFERENCES web_forms(id) ON DELETE SET NULL,
  content jsonb NOT NULL DEFAULT '{}', other jsonb, rules jsonb NOT NULL DEFAULT '{}', segment_id bigint REFERENCES segments(id) ON DELETE SET NULL,
  starts_at timestamptz, ends_at timestamptz, position int NOT NULL DEFAULT 0, enabled boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON site_boxes(site_id) WHERE enabled;
CREATE INDEX ON site_boxes(company_id);
COMMENT ON COLUMN site_boxes.other IS 'A second version. Half of the visitors see it';
COMMENT ON COLUMN site_boxes.segment_id IS 'Only known people of this group see it';

CREATE TABLE site_box_days (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, box_id bigint NOT NULL REFERENCES site_boxes(id) ON DELETE CASCADE, day date NOT NULL, version smallint NOT NULL DEFAULT 1,
  shown int NOT NULL DEFAULT 0, clicked int NOT NULL DEFAULT 0, done int NOT NULL DEFAULT 0, closed int NOT NULL DEFAULT 0, PRIMARY KEY (box_id,day,version)
);
CREATE INDEX ON site_box_days(company_id,day);

-- Who took the offer of a box, to see what they bought later.
CREATE TABLE site_box_people (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, box_id bigint NOT NULL REFERENCES site_boxes(id) ON DELETE CASCADE, visitor_id bigint NOT NULL REFERENCES visitors(id) ON DELETE CASCADE,
  version smallint NOT NULL DEFAULT 1, at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (box_id,visitor_id)
);
CREATE INDEX ON site_box_people(visitor_id);
