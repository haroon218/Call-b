-- Companies that contacts work for.
CREATE TABLE organizations (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, website text NOT NULL DEFAULT '', phone text NOT NULL DEFAULT '', email text NOT NULL DEFAULT '',
  industry text NOT NULL DEFAULT '', size text NOT NULL DEFAULT '', city text NOT NULL DEFAULT '', address text NOT NULL DEFAULT '', owner_id bigint REFERENCES users(id) ON DELETE SET NULL, tags text[] NOT NULL DEFAULT '{}',
  about text NOT NULL DEFAULT '', custom jsonb NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX organizations_name ON organizations(company_id,lower(name));
ALTER TABLE contacts ADD COLUMN org_id bigint REFERENCES organizations(id) ON DELETE SET NULL;
CREATE INDEX ON contacts(org_id);
-- Every way that brings contacts writes the name of their company. The link follows by itself.
CREATE FUNCTION contact_org() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP='UPDATE' AND NEW.organization=OLD.organization AND NEW.org_id IS NOT DISTINCT FROM OLD.org_id THEN RETURN NEW; END IF;
  NEW.organization := left(btrim(regexp_replace(NEW.organization,'\s+',' ','g')),200);
  IF NEW.organization='' THEN NEW.org_id := NULL; RETURN NEW; END IF;
  SELECT id INTO NEW.org_id FROM organizations WHERE company_id=NEW.company_id AND lower(name)=lower(NEW.organization);
  IF NEW.org_id IS NULL THEN
    INSERT INTO organizations(company_id,name,city) VALUES(NEW.company_id,NEW.organization,NEW.city) ON CONFLICT (company_id,lower(name)) DO UPDATE SET name=organizations.name RETURNING id INTO NEW.org_id;
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER contact_org BEFORE INSERT OR UPDATE OF organization ON contacts FOR EACH ROW EXECUTE FUNCTION contact_org();
UPDATE contacts SET organization=organization||' ' WHERE btrim(organization)<>'';
CREATE FUNCTION org_names() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP='DELETE' THEN UPDATE contacts SET organization='' WHERE org_id=OLD.id; RETURN OLD; END IF;
  IF NEW.name<>OLD.name THEN UPDATE contacts SET organization=NEW.name WHERE org_id=NEW.id; END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER org_rename AFTER UPDATE OF name ON organizations FOR EACH ROW EXECUTE FUNCTION org_names();
CREATE TRIGGER org_delete BEFORE DELETE ON organizations FOR EACH ROW EXECUTE FUNCTION org_names();

-- Several pipelines, each with its own stages.
CREATE TABLE pipelines (id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, position int NOT NULL DEFAULT 0, ask_reason boolean NOT NULL DEFAULT true);
CREATE INDEX ON pipelines(company_id);
INSERT INTO pipelines(company_id,name) SELECT id,'Sales' FROM companies;
ALTER TABLE stages ADD COLUMN pipeline_id bigint REFERENCES pipelines(id) ON DELETE CASCADE, ADD COLUMN stuck_days int NOT NULL DEFAULT 0, ADD COLUMN chance int NOT NULL DEFAULT 50;
UPDATE stages s SET pipeline_id=(SELECT id FROM pipelines p WHERE p.company_id=s.company_id ORDER BY id LIMIT 1);
UPDATE stages s SET chance=CASE kind WHEN 'won' THEN 100 WHEN 'lost' THEN 0 ELSE x.c END FROM (SELECT id,(100*row_number() OVER (PARTITION BY company_id ORDER BY position,id)/(count(*) OVER (PARTITION BY company_id)+1))::int AS c FROM stages WHERE kind='open') x WHERE x.id=s.id OR s.kind<>'open';
-- Whoever adds a stage or a deal without naming a pipeline means the first one.
CREATE FUNCTION stage_pipeline() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.pipeline_id IS NULL THEN SELECT id INTO NEW.pipeline_id FROM pipelines WHERE company_id=NEW.company_id ORDER BY position,id LIMIT 1; END IF;
  IF NEW.pipeline_id IS NULL THEN INSERT INTO pipelines(company_id,name) VALUES(NEW.company_id,'Sales') RETURNING id INTO NEW.pipeline_id; END IF;
  NEW.chance := CASE NEW.kind WHEN 'won' THEN 100 WHEN 'lost' THEN 0 ELSE NEW.chance END;
  RETURN NEW;
END $$;
CREATE TRIGGER stage_pipeline BEFORE INSERT OR UPDATE ON stages FOR EACH ROW EXECUTE FUNCTION stage_pipeline();
ALTER TABLE stages ALTER COLUMN pipeline_id SET NOT NULL;
CREATE INDEX ON stages(pipeline_id);

CREATE TABLE lost_reasons (id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, position int NOT NULL DEFAULT 0);
CREATE INDEX ON lost_reasons(company_id);
INSERT INTO lost_reasons(company_id,name,position) SELECT c.id,r.name,r.n FROM companies c,(VALUES ('Too expensive',0),('Chose somebody else',1),('No budget',2),('No answer anymore',3),('Does not fit',4)) r(name,n);
ALTER TABLE deals ADD COLUMN org_id bigint REFERENCES organizations(id) ON DELETE SET NULL, ADD COLUMN lost_reason_id bigint REFERENCES lost_reasons(id) ON DELETE SET NULL, ADD COLUMN lost_note text NOT NULL DEFAULT '',
  ADD COLUMN stage_since timestamptz NOT NULL DEFAULT now(), ADD COLUMN stuck_told_at timestamptz, ADD COLUMN custom jsonb NOT NULL DEFAULT '{}';
UPDATE deals SET stage_since=coalesce(closed_at,updated_at);
CREATE INDEX ON deals(org_id);
-- The way of each deal through the stages.
CREATE TABLE deal_moves (id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, deal_id bigint NOT NULL REFERENCES deals(id) ON DELETE CASCADE, from_stage bigint REFERENCES stages(id) ON DELETE SET NULL, to_stage bigint REFERENCES stages(id) ON DELETE SET NULL,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, seconds bigint NOT NULL DEFAULT 0, at timestamptz NOT NULL DEFAULT now());
CREATE INDEX ON deal_moves(company_id,at); CREATE INDEX ON deal_moves(deal_id);
CREATE FUNCTION deal_before() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.org_id IS NULL AND NEW.contact_id IS NOT NULL AND (TG_OP='INSERT' OR NEW.contact_id IS DISTINCT FROM OLD.contact_id) THEN SELECT org_id INTO NEW.org_id FROM contacts WHERE id=NEW.contact_id; END IF;
  IF TG_OP='UPDATE' AND NEW.stage_id<>OLD.stage_id THEN
    NEW.stage_since := now(); NEW.stuck_told_at := NULL;
    IF (SELECT kind FROM stages WHERE id=NEW.stage_id)<>'lost' THEN NEW.lost_reason_id := NULL; NEW.lost_note := ''; END IF;
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER deal_before BEFORE INSERT OR UPDATE ON deals FOR EACH ROW EXECUTE FUNCTION deal_before();
CREATE FUNCTION deal_after() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP='INSERT' THEN INSERT INTO deal_moves(company_id,deal_id,to_stage,user_id) VALUES(NEW.company_id,NEW.id,NEW.stage_id,nullif(current_setting('app.user_id',true),'')::bigint);
  ELSIF NEW.stage_id<>OLD.stage_id THEN INSERT INTO deal_moves(company_id,deal_id,from_stage,to_stage,user_id,seconds) VALUES(NEW.company_id,NEW.id,OLD.stage_id,NEW.stage_id,nullif(current_setting('app.user_id',true),'')::bigint,extract(epoch FROM now()-OLD.stage_since)::bigint); END IF;
  RETURN NULL;
END $$;
CREATE TRIGGER deal_after AFTER INSERT OR UPDATE ON deals FOR EACH ROW EXECUTE FUNCTION deal_after();
INSERT INTO deal_moves(company_id,deal_id,to_stage,at) SELECT company_id,id,stage_id,created_at FROM deals;

-- Fields that a company adds by itself.
ALTER TABLE tickets ADD COLUMN custom jsonb NOT NULL DEFAULT '{}';
CREATE TABLE custom_fields (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, entity text NOT NULL CHECK (entity IN ('contacts','organizations','deals','tickets')), key text NOT NULL DEFAULT '', name text NOT NULL,
  kind text NOT NULL, options text[] NOT NULL DEFAULT '{}', required boolean NOT NULL DEFAULT false, in_list boolean NOT NULL DEFAULT false, help text NOT NULL DEFAULT '', position int NOT NULL DEFAULT 0, UNIQUE(company_id,entity,key)
);
-- A list with its filters, columns and order, kept by a person or for the team.
CREATE TABLE saved_views (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE, resource text NOT NULL, name text NOT NULL,
  filters jsonb NOT NULL DEFAULT '[]', columns text[] NOT NULL DEFAULT '{}', sort text NOT NULL DEFAULT '', shared boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON saved_views(company_id,resource);
