-- Areas, and visits to customers on the road: the route of a day, arriving, what was done there, and visits that repeat.
CREATE TABLE areas (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, about text NOT NULL DEFAULT '', cities text[] NOT NULL DEFAULT '{}', words text[] NOT NULL DEFAULT '{}', -- parts of an address, for example a quarter or a postcode
  lat double precision CHECK (lat BETWEEN -90 AND 90), lng double precision CHECK (lng BETWEEN -180 AND 180), km double precision CHECK (km>0 AND km<=2000),
  user_id bigint REFERENCES users ON DELETE SET NULL, assign boolean NOT NULL DEFAULT false, position int NOT NULL DEFAULT 0, active boolean NOT NULL DEFAULT true,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(), CHECK (num_nonnulls(lat,lng,km) IN (0,3)));
CREATE INDEX ON areas(company_id,position);

ALTER TABLE contacts ADD COLUMN area_id bigint REFERENCES areas ON DELETE SET NULL, ADD COLUMN area_by_hand boolean NOT NULL DEFAULT false,
  ADD COLUMN lat double precision CHECK (lat BETWEEN -90 AND 90), ADD COLUMN lng double precision CHECK (lng BETWEEN -180 AND 180), ADD COLUMN place_from text NOT NULL DEFAULT '', ADD CHECK (num_nonnulls(lat,lng)<>1);
CREATE INDEX contacts_area ON contacts(area_id) WHERE area_id IS NOT NULL;

CREATE FUNCTION km_between(a1 double precision,o1 double precision,a2 double precision,o2 double precision) RETURNS double precision LANGUAGE sql IMMUTABLE AS
  $$ SELECT 12742*asin(least(1,sqrt(power(sin(radians(a2-a1)/2),2)+cos(radians(a1))*cos(radians(a2))*power(sin(radians(o2-o1)/2),2)))) $$;

-- The area of an address. A part of the address says more than a circle, and a circle more than a city.
CREATE FUNCTION area_for(co bigint,city text,address text,la double precision,lo double precision) RETURNS bigint LANGUAGE sql STABLE AS $$
  SELECT a.id FROM areas a CROSS JOIN LATERAL (SELECT EXISTS (SELECT 1 FROM unnest(a.words) w WHERE position(lower(w) IN lower(address||' '||city))>0) AS w,
      coalesce(km_between(a.lat,a.lng,la,lo)<=a.km,false) AS c, trim(city)<>'' AND EXISTS (SELECT 1 FROM unnest(a.cities) t WHERE lower(t)=lower(trim(city))) AS t) m
    WHERE a.company_id=co AND a.active AND (m.w OR m.c OR m.t) ORDER BY m.w DESC,m.c DESC,a.position,a.id LIMIT 1 $$;

CREATE FUNCTION contact_area() RETURNS trigger LANGUAGE plpgsql AS $$ DECLARE boss bigint; BEGIN
  IF NOT NEW.area_by_hand THEN NEW.area_id := area_for(NEW.company_id,NEW.city,NEW.address,NEW.lat,NEW.lng); END IF;
  IF TG_OP='INSERT' AND NEW.area_id IS NOT NULL AND NEW.owner_id IS NULL THEN
    SELECT a.user_id INTO boss FROM areas a JOIN users u ON u.id=a.user_id AND u.status='active' WHERE a.id=NEW.area_id AND a.assign;
    NEW.owner_id := boss;
  END IF;
  RETURN NEW; END $$;
CREATE TRIGGER b_area BEFORE INSERT OR UPDATE OF city,address,lat,lng,area_by_hand ON contacts FOR EACH ROW EXECUTE FUNCTION contact_area();

CREATE TABLE visit_kinds (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, about text NOT NULL DEFAULT '', minutes int NOT NULL DEFAULT 30 CHECK (minutes BETWEEN 1 AND 1440), steps jsonb NOT NULL DEFAULT '[]',
  position int NOT NULL DEFAULT 0, active boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON visit_kinds(company_id,position);

CREATE TABLE visit_setup (
  company_id bigint PRIMARY KEY REFERENCES companies ON DELETE CASCADE,
  need_place boolean NOT NULL DEFAULT false, far_metres int NOT NULL DEFAULT 300 CHECK (far_metres BETWEEN 20 AND 100000), block_far boolean NOT NULL DEFAULT false,
  starts time NOT NULL DEFAULT '09:00', speed int NOT NULL DEFAULT 30 CHECK (speed BETWEEN 1 AND 200), km_price numeric(10,2) NOT NULL DEFAULT 0 CHECK (km_price>=0),
  tell text NOT NULL DEFAULT '' CHECK (tell IN ('','sms','email','both')), tell_at time NOT NULL DEFAULT '17:00', tell_text text NOT NULL DEFAULT '',
  again_days int NOT NULL DEFAULT 0 CHECK (again_days BETWEEN 0 AND 90), order_as text NOT NULL DEFAULT 'quote' CHECK (order_as IN ('quote','invoice')), updated_at timestamptz NOT NULL DEFAULT now());
COMMENT ON COLUMN visit_setup.again_days IS 'Nobody was there, or the visit did not happen: it is planned again after this many days. 0: no.';

CREATE TABLE visit_rhythms (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL, segment_id bigint REFERENCES segments ON DELETE SET NULL, area_ids bigint[] NOT NULL DEFAULT '{}', every_days int NOT NULL DEFAULT 14 CHECK (every_days BETWEEN 1 AND 730),
  weekdays int[] NOT NULL DEFAULT '{1,2,3,4,5}', kind_id bigint REFERENCES visit_kinds ON DELETE SET NULL, who text NOT NULL DEFAULT 'owner' CHECK (who IN ('owner','area','user')), user_id bigint REFERENCES users ON DELETE SET NULL,
  per_day int NOT NULL DEFAULT 10 CHECK (per_day BETWEEN 1 AND 60), ahead int NOT NULL DEFAULT 14 CHECK (ahead BETWEEN 1 AND 90), aim text NOT NULL DEFAULT '', active boolean NOT NULL DEFAULT true, ran_at timestamptz, problem text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON visit_rhythms(company_id);

CREATE TABLE field_visits (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  contact_id bigint NOT NULL REFERENCES contacts ON DELETE CASCADE, user_id bigint REFERENCES users ON DELETE SET NULL, kind_id bigint REFERENCES visit_kinds ON DELETE SET NULL, rhythm_id bigint REFERENCES visit_rhythms ON DELETE SET NULL,
  deal_id bigint REFERENCES deals ON DELETE SET NULL, day date NOT NULL, at time, position int NOT NULL DEFAULT 1000, minutes int NOT NULL DEFAULT 30 CHECK (minutes BETWEEN 1 AND 1440), aim text NOT NULL DEFAULT '',
  status text NOT NULL DEFAULT 'planned' CHECK (status IN ('planned','there','done','nobody','missed','cancelled')), steps jsonb, answers jsonb NOT NULL DEFAULT '{}',
  in_at timestamptz, in_lat double precision, in_lng double precision, in_acc int, away int, out_at timestamptz, out_lat double precision, out_lng double precision,
  result text NOT NULL DEFAULT '' CHECK (result IN ('','good','later','no')), notes text NOT NULL DEFAULT '', quote_id bigint REFERENCES quotes ON DELETE SET NULL, bill_id bigint REFERENCES bills ON DELETE SET NULL, next_id bigint REFERENCES field_visits ON DELETE SET NULL,
  told_at timestamptz, source text NOT NULL DEFAULT 'hand', created_by bigint REFERENCES users ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now());
COMMENT ON COLUMN field_visits.away IS 'Metres between the phone and the known place of the customer when the person arrived';
CREATE INDEX ON field_visits(company_id,day);
CREATE INDEX ON field_visits(user_id,day);
CREATE INDEX ON field_visits(contact_id,day);
CREATE INDEX ON field_visits(rhythm_id) WHERE rhythm_id IS NOT NULL;
CREATE INDEX ON field_visits(deal_id) WHERE deal_id IS NOT NULL;
CREATE INDEX ON field_visits(quote_id) WHERE quote_id IS NOT NULL;
CREATE INDEX ON field_visits(bill_id) WHERE bill_id IS NOT NULL;
CREATE INDEX ON field_visits(next_id) WHERE next_id IS NOT NULL;
CREATE INDEX ON field_visits(day) WHERE status IN ('planned','there');

CREATE TABLE visit_days (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users ON DELETE CASCADE, day date NOT NULL,
  km numeric(8,1) CHECK (km BETWEEN 0 AND 5000), note text NOT NULL DEFAULT '', UNIQUE (user_id,day));
COMMENT ON TABLE visit_days IS 'What a person wrote down for a day on the road';
CREATE INDEX ON visit_days(company_id,day);

ALTER TABLE record_files ADD COLUMN visit_id bigint REFERENCES field_visits ON DELETE SET NULL;
CREATE INDEX ON record_files(visit_id) WHERE visit_id IS NOT NULL;

-- Who sees only some customers sees the visits to them, and the own visits.
CREATE POLICY seen ON field_visits AS RESTRICTIVE TO sy_app USING ((SELECT see_ids('contacts')) IS NULL OR coalesce(user_id,0)=ANY((SELECT see_ids('contacts'))::bigint[]) OR contact_id IN (SELECT see_own()) OR see_passed('field_visits',id));
CREATE TRIGGER a_see_pass BEFORE INSERT OR UPDATE ON field_visits FOR EACH ROW EXECUTE FUNCTION see_pass();

UPDATE roles SET permissions=permissions||'{visits.view}'::text[] WHERE 'contacts.edit'=ANY(permissions) AND NOT 'visits.view'=ANY(permissions);
UPDATE roles SET permissions=permissions||'{visits.edit}'::text[] WHERE 'contacts.edit'=ANY(permissions) AND permissions && '{plan.edit,settings.edit}'::text[] AND NOT 'visits.edit'=ANY(permissions);
