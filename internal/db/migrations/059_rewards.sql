-- Rewards: customers collect points for orders and other things, take gifts for them, climb levels and bring friends.
CREATE TABLE reward_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, enabled boolean NOT NULL DEFAULT false, code text NOT NULL UNIQUE DEFAULT substr(replace(gen_random_uuid()::text,'-',''),1,12),
  name text NOT NULL DEFAULT 'Rewards', unit text NOT NULL DEFAULT 'points', intro text NOT NULL DEFAULT '', terms text NOT NULL DEFAULT '',
  per_amount numeric(14,2) NOT NULL DEFAULT 100 CHECK (per_amount>0), per_points int NOT NULL DEFAULT 1 CHECK (per_points BETWEEN 0 AND 100000), auto boolean NOT NULL DEFAULT true, since timestamptz NOT NULL DEFAULT now(),
  wait_days int NOT NULL DEFAULT 14 CHECK (wait_days BETWEEN 0 AND 180), blind_days int NOT NULL DEFAULT 30 CHECK (blind_days BETWEEN 0 AND 365),
  expire_months int NOT NULL DEFAULT 12 CHECK (expire_months BETWEEN 0 AND 60), warn_days int NOT NULL DEFAULT 30 CHECK (warn_days BETWEEN 0 AND 180),
  level_by text NOT NULL DEFAULT 'spent' CHECK (level_by IN ('spent','points')), level_months int NOT NULL DEFAULT 12 CHECK (level_months BETWEEN 0 AND 60), hand_most int NOT NULL DEFAULT 500 CHECK (hand_most>=0),
  friend_on boolean NOT NULL DEFAULT false, friend_points int NOT NULL DEFAULT 500 CHECK (friend_points BETWEEN 0 AND 1000000), friend_coupon_id bigint REFERENCES coupons(id) ON DELETE SET NULL,
  friend_min numeric(14,2) NOT NULL DEFAULT 0, friend_most int NOT NULL DEFAULT 10 CHECK (friend_most BETWEEN 0 AND 1000), friend_words text NOT NULL DEFAULT '', shop_url text NOT NULL DEFAULT '',
  tell text[] NOT NULL DEFAULT '{joined,earned,level,expiring,friend}', run_at timestamptz, counted boolean NOT NULL DEFAULT false, created_at timestamptz NOT NULL DEFAULT now()
);
COMMENT ON COLUMN reward_setup.wait_days IS 'Points of an order count so many days after it arrived, when it can not come back any more';
COMMENT ON COLUMN reward_setup.blind_days IS 'The same when nobody tells us that the order arrived: so many days after the order';
COMMENT ON COLUMN reward_setup.counted IS 'The first count is done. It tells nobody, because it is about old orders';
COMMENT ON COLUMN reward_setup.hand_most IS 'So many points may somebody give by hand who does not run the program';

CREATE TABLE reward_levels (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, starts numeric(14,2) NOT NULL DEFAULT 0 CHECK (starts>=0),
  times numeric(5,2) NOT NULL DEFAULT 1 CHECK (times BETWEEN 0 AND 20), bonus int NOT NULL DEFAULT 0 CHECK (bonus BETWEEN 0 AND 1000000), perks text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX ON reward_levels(company_id, starts);

CREATE TABLE reward_ways (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, act text NOT NULL, points int NOT NULL CHECK (points BETWEEN 1 AND 1000000), at_most int NOT NULL DEFAULT 1 CHECK (at_most BETWEEN 1 AND 1000),
  since timestamptz NOT NULL DEFAULT now(), enabled boolean NOT NULL DEFAULT true, UNIQUE (company_id, act)
);
COMMENT ON COLUMN reward_ways.at_most IS 'In one year';

CREATE TABLE reward_gifts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, note text NOT NULL DEFAULT '', points int NOT NULL CHECK (points BETWEEN 1 AND 10000000),
  coupon_id bigint REFERENCES coupons(id) ON DELETE SET NULL, by_hand boolean NOT NULL DEFAULT false, level_id bigint REFERENCES reward_levels(id) ON DELETE SET NULL, at_most int NOT NULL DEFAULT 0 CHECK (at_most BETWEEN 0 AND 1000),
  enabled boolean NOT NULL DEFAULT true, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON reward_gifts(company_id, points);
COMMENT ON COLUMN reward_gifts.at_most IS 'So often for one person. 0: as often as they want';

CREATE TABLE reward_members (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, contact_id bigint NOT NULL UNIQUE REFERENCES contacts(id) ON DELETE CASCADE,
  code text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''), friend_code text NOT NULL, source text NOT NULL DEFAULT '', joined_at timestamptz NOT NULL DEFAULT now(),
  balance int NOT NULL DEFAULT 0, waiting int NOT NULL DEFAULT 0, earned int NOT NULL DEFAULT 0, counts numeric(14,2) NOT NULL DEFAULT 0, level_id bigint REFERENCES reward_levels(id) ON DELETE SET NULL, level_at timestamptz,
  birthday date, birthday_at timestamptz, last_at timestamptz NOT NULL DEFAULT now(), warned_at timestamptz, seen_at timestamptz, ip text NOT NULL DEFAULT '', blocked boolean NOT NULL DEFAULT false, blocked_why text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX ON reward_members(company_id, friend_code);
CREATE INDEX ON reward_members(company_id, balance DESC);
CREATE INDEX ON reward_members(level_id);
COMMENT ON COLUMN reward_members.counts IS 'What counts for the level: spent, or points earned, in the time of the levels';
COMMENT ON COLUMN reward_members.ip IS 'Where the page was opened last, to notice people who bring themselves';

-- Every change of points. Nothing is ever changed without a line here.
CREATE TABLE reward_moves (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, contact_id bigint NOT NULL REFERENCES contacts(id) ON DELETE CASCADE, key text NOT NULL DEFAULT '',
  kind text NOT NULL CHECK (kind IN ('order','back','way','friend','level','gift','hand','expired')), act text NOT NULL DEFAULT '', points int NOT NULL, state text NOT NULL DEFAULT 'good' CHECK (state IN ('waiting','held','good','gone')),
  at timestamptz NOT NULL DEFAULT now(), good_at timestamptz, amount numeric(14,2) NOT NULL DEFAULT 0, times numeric(5,2) NOT NULL DEFAULT 1, note text NOT NULL DEFAULT '', user_id bigint REFERENCES users(id) ON DELETE SET NULL,
  gift_id bigint REFERENCES reward_gifts(id) ON DELETE SET NULL, code text NOT NULL DEFAULT '', until timestamptz, open boolean NOT NULL DEFAULT false, told boolean NOT NULL DEFAULT false
);
CREATE UNIQUE INDEX ON reward_moves(company_id, key) WHERE key<>'';
CREATE INDEX ON reward_moves(contact_id, at DESC);
CREATE INDEX ON reward_moves(company_id, at DESC);
CREATE INDEX ON reward_moves(good_at) WHERE state='waiting';
CREATE INDEX ON reward_moves(company_id, id) WHERE open;
COMMENT ON COLUMN reward_moves.key IS 'What it is for, so that nothing is counted twice: s:c12 a sale, b:c12 a sale that came back, w:review:7, f:3 a friend, l:2:2027 a level';
COMMENT ON COLUMN reward_moves.open IS 'A gift that somebody of the team still has to hand over';

CREATE TABLE reward_friends (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, contact_id bigint NOT NULL REFERENCES contacts(id) ON DELETE CASCADE, friend_id bigint REFERENCES contacts(id) ON DELETE CASCADE,
  state text NOT NULL DEFAULT 'open' CHECK (state IN ('open','ordered','good','refused')), why text NOT NULL DEFAULT '', signs text[] NOT NULL DEFAULT '{}', looked_at timestamptz, looked_by bigint REFERENCES users(id) ON DELETE SET NULL,
  ip text NOT NULL DEFAULT '', code text NOT NULL DEFAULT '', code_id bigint REFERENCES coupon_codes(id) ON DELETE SET NULL, sale text NOT NULL DEFAULT '', amount numeric(14,2) NOT NULL DEFAULT 0, at timestamptz NOT NULL DEFAULT now(), ordered_at timestamptz, good_at timestamptz
);
CREATE UNIQUE INDEX ON reward_friends(company_id, friend_id) WHERE friend_id IS NOT NULL;
CREATE INDEX ON reward_friends(contact_id);
CREATE INDEX ON reward_friends(company_id, at DESC);
COMMENT ON COLUMN reward_friends.signs IS 'What looks as if somebody brought themselves. A person decides';

-- All sales with their end: good (it arrived, or a deal was won), open, or gone (cancelled or sent back). An order from a chat that is confirmed by phone is one sale.
CREATE INDEX ON chat_orders(robo_id) WHERE robo_id IS NOT NULL;
CREATE FUNCTION sale_states(company bigint) RETURNS TABLE(sale text, contact_id bigint, at timestamptz, amount numeric, currency text, state text, end_at timestamptz, address text, numbers text[])
LANGUAGE sql STABLE AS $$
  SELECT 'c'||c.id,c.contact_id,c.created_at,c.amount,c.currency,CASE WHEN c.status='cancelled' OR o.status='cancelled' OR o.delivery='returned' OR EXISTS (SELECT 1 FROM parcels p WHERE p.order_id=c.id AND p.state='returned') THEN 'gone' WHEN c.status='done' OR o.delivery='delivered' THEN 'good' ELSE 'open' END,
    CASE WHEN c.status='done' OR o.delivery='delivered' THEN coalesce(c.done_at,o.delivery_at,now()) END,concat_ws(' ',c.data->>'address',c.data->>'city'),ARRAY['C'||c.id,ltrim(c.external_number,'#')]
    FROM chat_orders c LEFT JOIN orders o ON o.id=c.robo_id WHERE c.company_id=company AND c.kind='order' AND c.contact_id IS NOT NULL
  UNION ALL SELECT 'o'||o.id,o.contact_id,o.created_at,o.amount,o.currency,CASE WHEN o.status='cancelled' OR o.delivery='returned' THEN 'gone' WHEN o.delivery='delivered' THEN 'good' ELSE 'open' END,CASE WHEN o.delivery='delivered' THEN coalesce(o.delivery_at,now()) END,concat_ws(' ',o.address,o.city),ARRAY[ltrim(o.number,'#')]
    FROM orders o WHERE o.company_id=company AND o.kind='order' AND o.contact_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM chat_orders c WHERE c.robo_id=o.id)
  UNION ALL SELECT 'd'||d.id,d.contact_id,coalesce(d.closed_at,d.created_at),d.amount,d.currency,'good',coalesce(d.closed_at,d.created_at),'','{}'
    FROM deals d JOIN stages g ON g.id=d.stage_id WHERE d.company_id=company AND g.kind='won' AND d.contact_id IS NOT NULL
  UNION ALL SELECT 'w'||x.id,x.contact_id,x.at,x.amount,x.currency,'open',NULL,'',ARRAY[ltrim(x.number,'#')] FROM site_sales x WHERE x.company_id=company AND x.order_id IS NULL AND x.contact_id IS NOT NULL $$;

UPDATE roles SET permissions=array_append(permissions,'rewards.give') WHERE permissions && '{outreach.edit,meta.edit}'::text[] AND NOT 'rewards.give'=ANY(permissions);

-- An address without what somebody adds to make a second one of it.
CREATE FUNCTION same_mail(a text) RETURNS text LANGUAGE sql IMMUTABLE AS $$
  SELECT CASE WHEN h IN ('gmail.com','googlemail.com') THEN replace(split_part(n,'+',1),'.','')||'@gmail.com' ELSE split_part(n,'+',1)||'@'||h END FROM (SELECT split_part(lower(trim(a)),'@',1) AS n,split_part(lower(trim(a)),'@',2) AS h) x $$;
