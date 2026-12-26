-- What customers say: surveys that ask by themselves or on demand, reviews of products and of the shop, and places on Instagram and Facebook where somebody names the company.
CREATE TABLE surveys (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, code text NOT NULL UNIQUE DEFAULT substr(replace(gen_random_uuid()::text,'-',''),1,12), kind text NOT NULL DEFAULT 'recommend' CHECK (kind IN ('recommend','happy','easy','own','review')),
  question text NOT NULL DEFAULT '', intro text NOT NULL DEFAULT '', questions jsonb NOT NULL DEFAULT '[]', thanks text NOT NULL DEFAULT '', thanks_mid text NOT NULL DEFAULT '', thanks_bad text NOT NULL DEFAULT '',
  link_text text NOT NULL DEFAULT '', link_url text NOT NULL DEFAULT '', coupon_id bigint REFERENCES coupons(id) ON DELETE SET NULL, ask_who boolean NOT NULL DEFAULT false, enabled boolean NOT NULL DEFAULT true,
  after text NOT NULL DEFAULT '' CHECK (after IN ('','bought','delivered','ticket','call','meeting')), since timestamptz, wait_hours int NOT NULL DEFAULT 24, way text NOT NULL DEFAULT 'email' CHECK (way IN ('email','sms','whatsapp')),
  subject text NOT NULL DEFAULT '', message text NOT NULL DEFAULT '', template_id bigint REFERENCES wa_templates(id) ON DELETE SET NULL, vars jsonb NOT NULL DEFAULT '[]',
  rest_days int NOT NULL DEFAULT 90, share int NOT NULL DEFAULT 100, remind_days int NOT NULL DEFAULT 0, from_hour int NOT NULL DEFAULT 9, to_hour int NOT NULL DEFAULT 20,
  tell_id bigint REFERENCES users(id) ON DELETE SET NULL, make_task boolean NOT NULL DEFAULT false, auto_show boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON COLUMN surveys.after IS 'Asks by itself after this happened. Empty: only when a message or a link asks';
COMMENT ON COLUMN surveys.rest_days IS 'A person who was asked anything in these days is left alone';
CREATE INDEX ON surveys(company_id);
CREATE TABLE survey_answers (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, survey_id bigint NOT NULL REFERENCES surveys(id) ON DELETE CASCADE, contact_id bigint REFERENCES contacts(id) ON DELETE CASCADE, code text NOT NULL UNIQUE,
  source text NOT NULL DEFAULT 'link', about text NOT NULL DEFAULT '', about_id bigint, user_id bigint REFERENCES users(id) ON DELETE SET NULL, state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting','sent','skipped','failed')), why text NOT NULL DEFAULT '',
  send_at timestamptz, sent_at timestamptz, reminded_at timestamptz, opened_at timestamptz, done_at timestamptz, complete boolean NOT NULL DEFAULT false, told boolean NOT NULL DEFAULT false,
  score int, mood text NOT NULL DEFAULT '' CHECK (mood IN ('','good','mid','bad')), answers jsonb NOT NULL DEFAULT '{}', words text NOT NULL DEFAULT '', handled_at timestamptz, handled_by bigint REFERENCES users(id) ON DELETE SET NULL, note text NOT NULL DEFAULT '', gift jsonb,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ON survey_answers(survey_id,about,about_id) WHERE about<>'';
CREATE INDEX ON survey_answers(company_id,done_at DESC) WHERE done_at IS NOT NULL;
CREATE INDEX ON survey_answers(survey_id,created_at DESC);
CREATE INDEX ON survey_answers(contact_id,sent_at DESC);
CREATE INDEX ON survey_answers(send_at) WHERE state='waiting';
CREATE INDEX ON survey_answers(done_at) WHERE done_at IS NOT NULL AND NOT told;
CREATE TABLE reviews (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, item_id bigint REFERENCES shop_items(id) ON DELETE SET NULL, product text NOT NULL DEFAULT '', ref text NOT NULL DEFAULT '', contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL,
  answer_id bigint REFERENCES survey_answers(id) ON DELETE SET NULL, name text NOT NULL DEFAULT '', stars smallint NOT NULL CHECK (stars BETWEEN 1 AND 5), text text NOT NULL DEFAULT '', files jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(files)='array'),
  status text NOT NULL DEFAULT 'waiting' CHECK (status IN ('waiting','shown','hidden')), why text NOT NULL DEFAULT '', source text NOT NULL DEFAULT 'ours', external_id text NOT NULL DEFAULT '', account_id bigint REFERENCES meta_accounts(id) ON DELETE CASCADE,
  bought boolean NOT NULL DEFAULT false, reply text NOT NULL DEFAULT '', replied_at timestamptz, replied_by bigint REFERENCES users(id) ON DELETE SET NULL, at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON COLUMN reviews.product IS 'Empty: about the shop';
CREATE INDEX ON reviews(company_id,status,at DESC);
CREATE INDEX ON reviews(item_id);
CREATE INDEX ON reviews(contact_id);
CREATE UNIQUE INDEX ON reviews(company_id,source,external_id) WHERE external_id<>'';
CREATE TABLE mentions (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, account_id bigint NOT NULL REFERENCES meta_accounts(id) ON DELETE CASCADE, kind text NOT NULL CHECK (kind IN ('post','comment','tag')), media_id text NOT NULL DEFAULT '', comment_id text NOT NULL DEFAULT '',
  name text NOT NULL DEFAULT '', text text NOT NULL DEFAULT '', image text NOT NULL DEFAULT '', link text NOT NULL DEFAULT '', likes int NOT NULL DEFAULT 0, comments int NOT NULL DEFAULT 0, state text NOT NULL DEFAULT 'open' CHECK (state IN ('open','done')),
  reply text NOT NULL DEFAULT '', replied_at timestamptz, replied_by bigint REFERENCES users(id) ON DELETE SET NULL, at timestamptz NOT NULL DEFAULT now(), UNIQUE (account_id,media_id,comment_id)
);
CREATE INDEX ON mentions(company_id,at DESC);
ALTER TABLE meta_accounts ADD tags_at timestamptz;
-- When an order of the chat arrived.
ALTER TABLE chat_orders ADD done_at timestamptz;
UPDATE chat_orders SET done_at=created_at WHERE status='done';
CREATE FUNCTION chat_order_done() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF NEW.status='done' AND NEW.done_at IS NULL THEN NEW.done_at=now(); END IF; RETURN NEW; END $$;
CREATE TRIGGER chat_order_done BEFORE INSERT OR UPDATE OF status ON chat_orders FOR EACH ROW EXECUTE FUNCTION chat_order_done();
CREATE FUNCTION open_hours(company bigint, a int, b int) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER SET search_path TO 'public' AS $$
  SELECT CASE WHEN a%24=b%24 THEN true WHEN a<b THEN h>=a AND h<b ELSE h>=a OR h<b END FROM (SELECT extract(hour FROM now() AT TIME ZONE timezone)::int AS h FROM companies WHERE id=company) x $$;

-- A survey asks about what happens from now on, not about everything before.
CREATE FUNCTION survey_since() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  IF NEW.after<>'' AND (TG_OP='INSERT' OR NEW.after<>OLD.after OR NEW.enabled AND NOT OLD.enabled) THEN NEW.since=now(); END IF; RETURN NEW; END $$;
CREATE TRIGGER survey_since BEFORE INSERT OR UPDATE ON surveys FOR EACH ROW EXECUTE FUNCTION survey_since();
