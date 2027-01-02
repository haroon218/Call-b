-- Parcels that could not be handed over, and goods that customers send back.

CREATE TABLE case_setup (
  company_id bigint PRIMARY KEY REFERENCES companies ON DELETE CASCADE,
  enabled boolean NOT NULL DEFAULT false,
  days int NOT NULL DEFAULT 5,
  off_days int[] NOT NULL DEFAULT '{7}',
  can_move boolean NOT NULL DEFAULT true,
  can_refuse boolean NOT NULL DEFAULT true,
  can_fetch boolean NOT NULL DEFAULT false,
  fetch_at text NOT NULL DEFAULT '',
  page_text text NOT NULL DEFAULT '',
  say text NOT NULL DEFAULT 'Hi {{name}}, {{courier}} could not hand over your parcel {{number}}. Tell us here when to come again: {{link}}',
  template_id bigint,
  by_sms boolean NOT NULL DEFAULT true,
  by_mail boolean NOT NULL DEFAULT true,
  call_on boolean NOT NULL DEFAULT false,
  call_minutes int NOT NULL DEFAULT 120,
  task_hours int NOT NULL DEFAULT 24,
  task_user_id bigint REFERENCES users ON DELETE SET NULL,
  end_act text NOT NULL DEFAULT '',
  end_hours int NOT NULL DEFAULT 48,
  max_tries int NOT NULL DEFAULT 3,
  reasons jsonb NOT NULL DEFAULT '[{"name":"Nobody at home","words":["not home","not at home","not available","nobody","closed","no one"]},{"name":"Address not found","words":["address","not found","wrong location","incomplete"]},{"name":"Could not be reached","words":["phone","no answer","not answering","unreachable","not responding","contact"]},{"name":"Customer refused","words":["refused","rejected","not accept","does not want","denied"]},{"name":"No money ready","words":["cash","money","payment","amount"]},{"name":"Asked for another day","words":["reschedule","later","another day","future delivery"]}]'
);

CREATE TABLE parcel_cases (
  id bigserial PRIMARY KEY,
  company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  code text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''),
  parcel_id bigint REFERENCES parcels ON DELETE CASCADE,
  order_id bigint REFERENCES orders ON DELETE CASCADE,
  call_id bigint REFERENCES orders ON DELETE SET NULL,
  courier_id bigint REFERENCES couriers ON DELETE SET NULL,
  contact_id bigint REFERENCES contacts ON DELETE SET NULL,
  conversation_id bigint REFERENCES conversations ON DELETE SET NULL,
  number text NOT NULL DEFAULT '',
  order_no text NOT NULL DEFAULT '',
  name text NOT NULL DEFAULT '',
  phone text NOT NULL DEFAULT '',
  email text NOT NULL DEFAULT '',
  address text NOT NULL DEFAULT '',
  city text NOT NULL DEFAULT '',
  amount numeric NOT NULL DEFAULT 0,
  currency text NOT NULL DEFAULT '',
  tries int NOT NULL DEFAULT 1,
  reason text NOT NULL DEFAULT '',
  words text NOT NULL DEFAULT '',
  state text NOT NULL DEFAULT 'ask' CHECK (state IN ('ask','answered','sent','done')),
  choice text NOT NULL DEFAULT '' CHECK (choice IN ('','again','fetch','refuse')),
  day date,
  new_address text NOT NULL DEFAULT '',
  new_city text NOT NULL DEFAULT '',
  new_phone text NOT NULL DEFAULT '',
  note text NOT NULL DEFAULT '',
  missed boolean NOT NULL DEFAULT false,
  by_way text NOT NULL DEFAULT '',
  user_id bigint REFERENCES users ON DELETE SET NULL,
  ways text[] NOT NULL DEFAULT '{}',
  asked_at timestamptz NOT NULL DEFAULT now(),
  called boolean NOT NULL DEFAULT false,
  person boolean NOT NULL DEFAULT false,
  answered_at timestamptz,
  told_at timestamptz,
  told_error text NOT NULL DEFAULT '',
  told_tries int NOT NULL DEFAULT 0,
  next_at timestamptz,
  outcome text NOT NULL DEFAULT '' CHECK (outcome IN ('','delivered','returned','closed')),
  history jsonb NOT NULL DEFAULT '[]',
  created_at timestamptz NOT NULL DEFAULT now(),
  closed_at timestamptz
);
CREATE UNIQUE INDEX ON parcel_cases(parcel_id) WHERE state<>'done' AND parcel_id IS NOT NULL;
CREATE UNIQUE INDEX ON parcel_cases(order_id) WHERE state<>'done' AND order_id IS NOT NULL;
CREATE INDEX ON parcel_cases(company_id,created_at DESC);
CREATE INDEX ON parcel_cases(call_id);
CREATE INDEX ON parcel_cases(contact_id);
CREATE INDEX ON parcel_cases(next_at) WHERE state IN ('ask','answered');

CREATE TABLE return_setup (
  company_id bigint PRIMARY KEY REFERENCES companies ON DELETE CASCADE,
  code text NOT NULL UNIQUE DEFAULT substr(replace(gen_random_uuid()::text,'-',''),1,16),
  enabled boolean NOT NULL DEFAULT false,
  days int NOT NULL DEFAULT 14,
  wishes text[] NOT NULL DEFAULT '{refund,exchange,credit}',
  credit_extra numeric NOT NULL DEFAULT 0,
  credit_days int NOT NULL DEFAULT 180,
  keep_off numeric NOT NULL DEFAULT 0,
  excluded text[] NOT NULL DEFAULT '{}',
  address text NOT NULL DEFAULT '',
  how text NOT NULL DEFAULT '',
  page_text text NOT NULL DEFAULT '',
  fee numeric NOT NULL DEFAULT 0,
  restock boolean NOT NULL DEFAULT true,
  send_days int NOT NULL DEFAULT 14,
  owner_id bigint REFERENCES users ON DELETE SET NULL
);

CREATE TABLE return_reasons (
  id bigserial PRIMARY KEY,
  company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL,
  photo boolean NOT NULL DEFAULT false,
  shop_pays boolean NOT NULL DEFAULT false,
  days int NOT NULL DEFAULT 0,
  ask text NOT NULL DEFAULT '',
  active boolean NOT NULL DEFAULT true,
  position int NOT NULL DEFAULT 0
);
CREATE INDEX ON return_reasons(company_id);

CREATE TABLE return_rules (
  id bigserial PRIMARY KEY,
  company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  name text NOT NULL,
  conds jsonb NOT NULL DEFAULT '[]',
  act text NOT NULL DEFAULT 'approve' CHECK (act IN ('approve','keep','decline','review')),
  say text NOT NULL DEFAULT '',
  active boolean NOT NULL DEFAULT true,
  position int NOT NULL DEFAULT 0
);
CREATE INDEX ON return_rules(company_id);

CREATE TABLE return_texts (
  id bigserial PRIMARY KEY,
  company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  state text NOT NULL,
  enabled boolean NOT NULL DEFAULT false,
  text text NOT NULL DEFAULT '',
  template_id bigint,
  by_sms boolean NOT NULL DEFAULT false,
  by_mail boolean NOT NULL DEFAULT true,
  UNIQUE (company_id,state)
);

CREATE TABLE returns (
  id bigserial PRIMARY KEY,
  company_id bigint NOT NULL REFERENCES companies ON DELETE CASCADE,
  code text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''),
  chat_order_id bigint REFERENCES chat_orders ON DELETE SET NULL,
  order_id bigint REFERENCES orders ON DELETE SET NULL,
  contact_id bigint REFERENCES contacts ON DELETE SET NULL,
  conversation_id bigint REFERENCES conversations ON DELETE SET NULL,
  order_no text NOT NULL DEFAULT '',
  name text NOT NULL DEFAULT '',
  phone text NOT NULL DEFAULT '',
  email text NOT NULL DEFAULT '',
  city text NOT NULL DEFAULT '',
  items jsonb NOT NULL DEFAULT '[]',
  whole boolean NOT NULL DEFAULT false,
  reason_id bigint REFERENCES return_reasons ON DELETE SET NULL,
  reason text NOT NULL DEFAULT '',
  words text NOT NULL DEFAULT '',
  photos bigint[] NOT NULL DEFAULT '{}',
  wish text NOT NULL DEFAULT 'refund' CHECK (wish IN ('refund','exchange','credit','keep')),
  instead text NOT NULL DEFAULT '',
  state text NOT NULL DEFAULT 'asked' CHECK (state IN ('asked','approved','sent','arrived','done','declined','cancelled')),
  amount numeric NOT NULL DEFAULT 0,
  fee numeric NOT NULL DEFAULT 0,
  currency text NOT NULL DEFAULT '',
  shop_pays boolean NOT NULL DEFAULT false,
  send_back boolean NOT NULL DEFAULT true,
  rule_id bigint REFERENCES return_rules ON DELETE SET NULL,
  why text NOT NULL DEFAULT '',
  note text NOT NULL DEFAULT '',
  tracking text NOT NULL DEFAULT '',
  carrier text NOT NULL DEFAULT '',
  way text NOT NULL DEFAULT '',
  reference text NOT NULL DEFAULT '',
  paid_back numeric NOT NULL DEFAULT 0,
  coupon_id bigint REFERENCES coupons ON DELETE SET NULL,
  credit text NOT NULL DEFAULT '',
  bill_id bigint REFERENCES bills ON DELETE SET NULL,
  new_order_id bigint REFERENCES chat_orders ON DELETE SET NULL,
  restocked boolean NOT NULL DEFAULT false,
  source text NOT NULL DEFAULT 'page',
  user_id bigint REFERENCES users ON DELETE SET NULL,
  delivered_at timestamptz,
  decided_at timestamptz,
  sent_at timestamptz,
  arrived_at timestamptz,
  done_at timestamptz,
  reminded_at timestamptz,
  history jsonb NOT NULL DEFAULT '[]',
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON returns(company_id,created_at DESC);
CREATE INDEX ON returns(chat_order_id);
CREATE INDEX ON returns(order_id);
CREATE INDEX ON returns(contact_id);
CREATE INDEX ON returns(company_id,state);

-- The credit of one return is a coupon that nobody else sees in the list.
ALTER TABLE coupons ADD COLUMN for_return boolean NOT NULL DEFAULT false;

INSERT INTO case_setup(company_id) SELECT id FROM companies ON CONFLICT DO NOTHING;
INSERT INTO return_setup(company_id) SELECT id FROM companies ON CONFLICT DO NOTHING;
UPDATE roles SET permissions=array_append(permissions,'returns.view') WHERE 'parcels.view'=ANY(permissions) AND NOT 'returns.view'=ANY(permissions);
UPDATE roles SET permissions=array_append(permissions,'returns.edit') WHERE 'parcels.edit'=ANY(permissions) AND NOT 'returns.edit'=ANY(permissions);

-- Points of an order that came back whole are taken back too.
CREATE OR REPLACE FUNCTION sale_states(company bigint) RETURNS TABLE(sale text, contact_id bigint, at timestamptz, amount numeric, currency text, state text, end_at timestamptz, address text, numbers text[])
LANGUAGE sql STABLE AS $$
  SELECT 'c'||c.id,c.contact_id,c.created_at,c.amount,c.currency,CASE WHEN c.status='cancelled' OR o.status='cancelled' OR o.delivery='returned' OR EXISTS (SELECT 1 FROM parcels p WHERE p.order_id=c.id AND p.state='returned') OR EXISTS (SELECT 1 FROM returns r WHERE r.chat_order_id=c.id AND r.state='done' AND r.whole AND r.wish<>'keep') THEN 'gone' WHEN c.status='done' OR o.delivery='delivered' THEN 'good' ELSE 'open' END,
    CASE WHEN c.status='done' OR o.delivery='delivered' THEN coalesce(c.done_at,o.delivery_at,now()) END,concat_ws(' ',c.data->>'address',c.data->>'city'),ARRAY['C'||c.id,ltrim(c.external_number,'#')]
    FROM chat_orders c LEFT JOIN orders o ON o.id=c.robo_id WHERE c.company_id=company AND c.kind='order' AND c.contact_id IS NOT NULL
  UNION ALL SELECT 'o'||o.id,o.contact_id,o.created_at,o.amount,o.currency,CASE WHEN o.status='cancelled' OR o.delivery='returned' OR EXISTS (SELECT 1 FROM returns r WHERE r.order_id=o.id AND r.state='done' AND r.whole AND r.wish<>'keep') THEN 'gone' WHEN o.delivery='delivered' THEN 'good' ELSE 'open' END,CASE WHEN o.delivery='delivered' THEN coalesce(o.delivery_at,now()) END,concat_ws(' ',o.address,o.city),ARRAY[ltrim(o.number,'#')]
    FROM orders o WHERE o.company_id=company AND o.kind='order' AND o.contact_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM chat_orders c WHERE c.robo_id=o.id)
  UNION ALL SELECT 'd'||d.id,d.contact_id,coalesce(d.closed_at,d.created_at),d.amount,d.currency,'good',coalesce(d.closed_at,d.created_at),'','{}'
    FROM deals d JOIN stages g ON g.id=d.stage_id WHERE d.company_id=company AND g.kind='won' AND d.contact_id IS NOT NULL
  UNION ALL SELECT 'w'||x.id,x.contact_id,x.at,x.amount,x.currency,'open',NULL,'',ARRAY[ltrim(x.number,'#')] FROM site_sales x WHERE x.company_id=company AND x.order_id IS NULL AND x.contact_id IS NOT NULL $$;

-- What every company starts with. All of it can be changed.
CREATE FUNCTION usual_returns(company bigint) RETURNS void LANGUAGE sql SET app.see TO '' AS $$
  INSERT INTO return_reasons(company_id,name,photo,shop_pays,days,ask,position) SELECT company,v.* FROM (VALUES
    ('Arrived damaged',true,true,30,'Please add a photo of the damage and of the box.',0),('Wrong product',true,true,30,'Please add a photo of what you got.',1),('Something is missing',false,true,30,'Tell us what is missing.',2),
    ('Does not fit',false,false,0,'Tell us which size you need.',3),('Different from the picture',false,false,0,'Tell us what is different.',4),('Came too late',false,true,0,'',5),('I changed my mind',false,false,0,'',6)) v WHERE NOT EXISTS (SELECT 1 FROM return_reasons WHERE company_id=company);
  INSERT INTO return_texts(company_id,state,enabled,text) SELECT company,v.a,true,v.b FROM (VALUES
    ('asked','Hi {{name}}, we have your request {{number}} for order {{order}}. We look at it and write to you soon.'),
    ('approved','Hi {{name}}, you can send the goods of return {{number}} back. Where to send them is here: {{link}}'),
    ('declined','Hi {{name}}, we cannot take the goods of return {{number}} back. {{reason}}'),
    ('remind','Hi {{name}}, we still wait for the goods of return {{number}}. Please send them soon: {{link}}'),
    ('arrived','Hi {{name}}, your return {{number}} has arrived. We check it and finish it in the next days.'),
    ('done','Hi {{name}}, your return {{number}} is finished. {{result}}')) v(a,b) ON CONFLICT DO NOTHING $$;
SELECT usual_returns(id) FROM companies;
