-- Codes for a discount: one for everybody, one for each person, or a list from elsewhere.
CREATE TABLE coupons (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL,
  kind text NOT NULL DEFAULT 'personal' CHECK (kind IN ('personal','shared','list')), code text NOT NULL DEFAULT '', prefix text NOT NULL DEFAULT '', shop_id bigint REFERENCES chat_shops(id) ON DELETE SET NULL,
  worth text NOT NULL DEFAULT 'percent' CHECK (worth IN ('percent','amount','shipping','other')), value numeric(14,2) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT '', min_amount numeric(14,2) NOT NULL DEFAULT 0, note text NOT NULL DEFAULT '',
  days int NOT NULL DEFAULT 0 CHECK (days BETWEEN 0 AND 365), ends_at timestamptz, once boolean NOT NULL DEFAULT true, combine boolean NOT NULL DEFAULT false, agents boolean NOT NULL DEFAULT false, enabled boolean NOT NULL DEFAULT true,
  external_id text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON coupons(company_id);
COMMENT ON COLUMN coupons.days IS 'A code is good for so many days after somebody got it. 0: as long as the coupon';
COMMENT ON COLUMN coupons.once IS 'Who used a code gets no second one';
COMMENT ON COLUMN coupons.agents IS 'Everybody who sees contacts may give a code by hand';

CREATE TABLE coupon_codes (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, coupon_id bigint NOT NULL REFERENCES coupons(id) ON DELETE CASCADE, code text NOT NULL, shared boolean NOT NULL DEFAULT false,
  contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, source text NOT NULL DEFAULT '', given_at timestamptz, until timestamptz, used_at timestamptz, external_id text NOT NULL DEFAULT '', checked_at timestamptz
);
CREATE UNIQUE INDEX ON coupon_codes(company_id, lower(code)) WHERE NOT shared;
CREATE INDEX ON coupon_codes(coupon_id, given_at);
CREATE INDEX ON coupon_codes(coupon_id, id) WHERE given_at IS NULL;
CREATE INDEX ON coupon_codes(contact_id) WHERE contact_id IS NOT NULL;
COMMENT ON COLUMN coupon_codes.shared IS 'The code of everybody. The row only says who got it';

CREATE TABLE coupon_uses (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, coupon_id bigint NOT NULL REFERENCES coupons(id) ON DELETE CASCADE, code_id bigint REFERENCES coupon_codes(id) ON DELETE CASCADE,
  contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL, number text NOT NULL DEFAULT '', amount numeric(14,2) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT '', at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ON coupon_uses(coupon_id, number) WHERE number<>'';
CREATE INDEX ON coupon_uses(code_id);
CREATE INDEX ON coupon_uses(company_id, at);
CREATE INDEX ON coupon_uses(contact_id) WHERE contact_id IS NOT NULL;
COMMENT ON COLUMN coupon_uses.number IS 'The order. Empty when the shop only said that the code was used';
ALTER TABLE outreach ADD COLUMN coupon_id bigint REFERENCES coupons(id) ON DELETE SET NULL;

-- Products that somebody waits for, and what changed in the shop.
CREATE TABLE product_waits (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, contact_id bigint NOT NULL REFERENCES contacts(id) ON DELETE CASCADE, item_id bigint NOT NULL REFERENCES shop_items(id) ON DELETE CASCADE,
  want text NOT NULL DEFAULT 'stock' CHECK (want IN ('stock','price')), price numeric(14,2) NOT NULL DEFAULT 0, source text NOT NULL DEFAULT '', created_at timestamptz NOT NULL DEFAULT now(), told_at timestamptz
);
CREATE UNIQUE INDEX ON product_waits(contact_id, item_id, want) WHERE told_at IS NULL;
CREATE INDEX ON product_waits(item_id) WHERE told_at IS NULL;
CREATE INDEX ON product_waits(company_id, created_at DESC);

CREATE TABLE item_changes (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, item_id bigint NOT NULL REFERENCES shop_items(id) ON DELETE CASCADE, kind text NOT NULL CHECK (kind IN ('back','cheaper')),
  old_price numeric(14,2), price numeric(14,2), at timestamptz NOT NULL DEFAULT now(), told_at timestamptz
);
CREATE INDEX ON item_changes(id) WHERE told_at IS NULL;
CREATE INDEX ON item_changes(item_id, at);
CREATE INDEX IF NOT EXISTS site_events_item ON site_events(item_id, at) WHERE kind='product' AND item_id IS NOT NULL;

CREATE FUNCTION item_changed() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ DECLARE k text := CASE WHEN NOT OLD.available THEN 'back' ELSE 'cheaper' END; BEGIN
  IF NOT EXISTS (SELECT 1 FROM item_changes WHERE item_id=NEW.id AND kind=k AND at>now()-interval '6 hours' AND told_at IS NULL) THEN
    INSERT INTO item_changes(company_id,item_id,kind,old_price,price) VALUES(NEW.company_id,NEW.id,k,OLD.price,NEW.price);
  END IF;
  RETURN NEW;
END $$;
CREATE TRIGGER item_changed AFTER UPDATE OF available, price ON shop_items FOR EACH ROW WHEN (NEW.available AND NOT NEW.hidden AND (NOT OLD.available OR NEW.price>0 AND NEW.price<=OLD.price*0.99)) EXECUTE FUNCTION item_changed();

ALTER TABLE visits ADD COLUMN told_at timestamptz;
COMMENT ON COLUMN visits.told_at IS 'When the event for a visit without a cart went out';
UPDATE visits SET told_at=now();
CREATE INDEX visits_untold ON visits(last_at) WHERE told_at IS NULL;
