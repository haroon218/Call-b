-- Better emails: designs, the best hour of each person, once more to those who did not open, and clicks for each place of a link.
ALTER TABLE outreach ADD COLUMN best_hour boolean NOT NULL DEFAULT false, ADD COLUMN again_days int NOT NULL DEFAULT 0, ADD COLUMN again_of bigint REFERENCES outreach(id) ON DELETE SET NULL, ADD COLUMN again_at timestamptz;
COMMENT ON COLUMN outreach.again_of IS 'Goes to the people who did not open that campaign';
CREATE INDEX ON outreach(again_of) WHERE again_of IS NOT NULL;
CREATE INDEX outreach_again_due ON outreach(finished_at) WHERE again_days>0 AND again_at IS NULL AND status='finished';

ALTER TABLE outreach_links ADD COLUMN place text NOT NULL DEFAULT '';
COMMENT ON COLUMN outreach_links.place IS 'Which part of the email, counted from 0';
CREATE TABLE outreach_clicks (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, link_id bigint NOT NULL REFERENCES outreach_links(id) ON DELETE CASCADE, person_id bigint NOT NULL REFERENCES outreach_people(id) ON DELETE CASCADE,
  at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (link_id, person_id)
);
CREATE INDEX ON outreach_clicks(person_id);
CREATE INDEX ON outreach_clicks(company_id);

CREATE TABLE mail_designs (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, content jsonb NOT NULL DEFAULT '{}', created_by bigint REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, name)
);

-- The hour in which somebody most often opens, clicks, answers or visits. Without a contact: the hour of all customers.
CREATE FUNCTION best_hour(company bigint, contact bigint, zone text) RETURNS int LANGUAGE sql STABLE SECURITY DEFINER SET search_path=public AS $$
  WITH s AS (
    SELECT opened_at AS at,1 AS w FROM outreach_people p WHERE p.company_id=company AND (contact IS NULL OR p.contact_id=contact) AND p.sent_at>now()-CASE WHEN contact IS NULL THEN interval '60 days' ELSE interval '1 year' END AND p.opened_at IS NOT NULL
    UNION ALL SELECT coalesce(clicked_at,replied_at),2 FROM outreach_people p WHERE p.company_id=company AND (contact IS NULL OR p.contact_id=contact) AND p.sent_at>now()-CASE WHEN contact IS NULL THEN interval '60 days' ELSE interval '1 year' END AND coalesce(p.clicked_at,p.replied_at) IS NOT NULL
    UNION ALL SELECT v.started_at,1 FROM visits v JOIN visitors r ON r.id=v.visitor_id WHERE v.company_id=company AND v.started_at>now()-interval '60 days' AND (contact IS NULL OR r.contact_id=contact)
  ), h AS (SELECT extract(hour FROM at AT TIME ZONE zone)::int AS hour,sum(w) AS w FROM s GROUP BY 1)
  SELECT a.hour FROM h a WHERE (SELECT sum(w) FROM h)>=CASE WHEN contact IS NULL THEN 20 ELSE 3 END
    ORDER BY a.w+coalesce((SELECT sum(b.w)*0.5 FROM h b WHERE (b.hour-a.hour+24)%24 IN (1,23)),0) DESC,a.hour LIMIT 1 $$;
REVOKE ALL ON FUNCTION best_hour(bigint,bigint,text) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION best_hour(bigint,bigint,text) TO sy_app, sy_sys;
