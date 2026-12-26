-- Websites of a company: who visits, what they look at, what is in the cart, and where they come from.
CREATE TABLE sites (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL,
  public_id text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text,'-',''), secret_enc text NOT NULL DEFAULT '',
  domains text[] NOT NULL DEFAULT '{}', currency text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT true, landing boolean NOT NULL DEFAULT false,
  ask boolean NOT NULL DEFAULT false, ask_text text NOT NULL DEFAULT '', ask_yes text NOT NULL DEFAULT '', ask_no text NOT NULL DEFAULT '', ask_link text NOT NULL DEFAULT '', respect boolean NOT NULL DEFAULT true,
  carts boolean NOT NULL DEFAULT true, cart_minutes int NOT NULL DEFAULT 60 CHECK (cart_minutes BETWEEN 10 AND 10080), make_contacts boolean NOT NULL DEFAULT true, only_signed boolean NOT NULL DEFAULT false,
  skip_ips text[] NOT NULL DEFAULT '{}', keep_days int NOT NULL DEFAULT 365 CHECK (keep_days BETWEEN 7 AND 1095), last_event_at timestamptz, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON sites(company_id);
CREATE UNIQUE INDEX ON sites(company_id) WHERE landing;
COMMENT ON COLUMN sites.ask IS 'Visitors are asked first. Without a yes only page views are counted, without anything about the person';
COMMENT ON COLUMN sites.respect IS 'A browser that says "do not track" counts as a no';
COMMENT ON COLUMN sites.landing IS 'The landing pages of the company are counted here';
COMMENT ON COLUMN sites.only_signed IS 'The page may only say who somebody is with a signature made from the secret';

CREATE TABLE visitors (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, site_id bigint NOT NULL REFERENCES sites(id) ON DELETE CASCADE, key text NOT NULL,
  contact_id bigint REFERENCES contacts(id) ON DELETE CASCADE, known_at timestamptz, known_by text NOT NULL DEFAULT '',
  first_at timestamptz NOT NULL DEFAULT now(), last_at timestamptz NOT NULL DEFAULT now(), visits int NOT NULL DEFAULT 0, pages int NOT NULL DEFAULT 0,
  way text NOT NULL DEFAULT '', source text NOT NULL DEFAULT '', campaign text NOT NULL DEFAULT '', landing text NOT NULL DEFAULT '', device text NOT NULL DEFAULT '', browser text NOT NULL DEFAULT '', lang text NOT NULL DEFAULT '',
  UNIQUE (site_id, key)
);
CREATE INDEX ON visitors(company_id, last_at DESC);
CREATE INDEX ON visitors(contact_id) WHERE contact_id IS NOT NULL;

CREATE TABLE visits (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, site_id bigint NOT NULL REFERENCES sites(id) ON DELETE CASCADE, visitor_id bigint NOT NULL REFERENCES visitors(id) ON DELETE CASCADE,
  started_at timestamptz NOT NULL DEFAULT now(), last_at timestamptz NOT NULL DEFAULT now(), pages int NOT NULL DEFAULT 0, seconds int NOT NULL DEFAULT 0,
  way text NOT NULL DEFAULT 'direct', source text NOT NULL DEFAULT '', medium text NOT NULL DEFAULT '', campaign text NOT NULL DEFAULT '', term text NOT NULL DEFAULT '', content text NOT NULL DEFAULT '', click jsonb NOT NULL DEFAULT '{}',
  outreach_id bigint REFERENCES outreach(id) ON DELETE SET NULL, landing text NOT NULL DEFAULT '', leaving text NOT NULL DEFAULT '', device text NOT NULL DEFAULT ''
);
CREATE INDEX ON visits(visitor_id, last_at DESC);
CREATE INDEX ON visits(company_id, started_at);
COMMENT ON COLUMN visits.way IS 'direct, search, ads, social, email, sms, whatsapp, ai, link or campaign';
COMMENT ON COLUMN visits.click IS 'Click numbers of ad networks, needed to tell them about a sale';

CREATE TABLE site_events (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, site_id bigint NOT NULL REFERENCES sites(id) ON DELETE CASCADE, visitor_id bigint NOT NULL REFERENCES visitors(id) ON DELETE CASCADE, visit_id bigint NOT NULL REFERENCES visits(id) ON DELETE CASCADE,
  at timestamptz NOT NULL DEFAULT now(), kind text NOT NULL, name text NOT NULL DEFAULT '', path text NOT NULL DEFAULT '', ref text NOT NULL DEFAULT '', item_id bigint REFERENCES shop_items(id) ON DELETE SET NULL, amount numeric(14,2), currency text NOT NULL DEFAULT '', data jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX ON site_events(visitor_id, at DESC);
CREATE INDEX ON site_events(company_id, at);
COMMENT ON COLUMN site_events.kind IS 'page, product, search, cart, checkout, order, form or an own name';

-- Page views of everybody, also of those who do not want to be remembered.
CREATE TABLE site_days (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, site_id bigint NOT NULL REFERENCES sites(id) ON DELETE CASCADE, day date NOT NULL, path text NOT NULL, views int NOT NULL DEFAULT 0, unknown int NOT NULL DEFAULT 0, PRIMARY KEY (site_id, day, path)
);

CREATE TABLE carts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, site_id bigint NOT NULL REFERENCES sites(id) ON DELETE CASCADE, visitor_id bigint NOT NULL REFERENCES visitors(id) ON DELETE CASCADE, contact_id bigint REFERENCES contacts(id) ON DELETE CASCADE,
  status text NOT NULL DEFAULT 'open' CHECK (status IN ('open','left','ordered','empty')), items jsonb NOT NULL DEFAULT '[]', pieces int NOT NULL DEFAULT 0, total numeric(14,2) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT '', url text NOT NULL DEFAULT '', checkout boolean NOT NULL DEFAULT false,
  created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(), left_at timestamptz, told_at timestamptz, ordered_at timestamptz, back boolean NOT NULL DEFAULT false
);
CREATE UNIQUE INDEX ON carts(visitor_id) WHERE status IN ('open','left');
CREATE INDEX ON carts(company_id, updated_at DESC);
CREATE INDEX ON carts(contact_id) WHERE contact_id IS NOT NULL;
CREATE INDEX ON carts(updated_at) WHERE status IN ('open','left') AND told_at IS NULL;
COMMENT ON COLUMN carts.told_at IS 'When the event for a left cart went out. It needs a contact';
COMMENT ON COLUMN carts.back IS 'Ordered after it had been left';

CREATE TABLE site_sales (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, site_id bigint NOT NULL REFERENCES sites(id) ON DELETE CASCADE, visitor_id bigint REFERENCES visitors(id) ON DELETE SET NULL, visit_id bigint REFERENCES visits(id) ON DELETE SET NULL, contact_id bigint REFERENCES contacts(id) ON DELETE SET NULL,
  number text NOT NULL, amount numeric(14,2) NOT NULL DEFAULT 0, currency text NOT NULL DEFAULT '', items jsonb NOT NULL DEFAULT '[]', at timestamptz NOT NULL DEFAULT now(), order_id bigint REFERENCES orders(id) ON DELETE SET NULL,
  UNIQUE (site_id, number)
);
CREATE INDEX ON site_sales(company_id, at);
CREATE INDEX ON site_sales(contact_id) WHERE contact_id IS NOT NULL;
COMMENT ON COLUMN site_sales.order_id IS 'The same order as the shop sent it. Then only that one counts';
CREATE INDEX IF NOT EXISTS orders_company_number ON orders(company_id, number);

-- An order that comes from the shop closes the cart and is the same as the one seen on the website.
CREATE FUNCTION order_meets_site() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER SET search_path=public AS $$ BEGIN
  IF NEW.kind<>'order' THEN RETURN NEW; END IF;
  UPDATE site_sales SET order_id=NEW.id, contact_id=coalesce(contact_id,NEW.contact_id) WHERE company_id=NEW.company_id AND order_id IS NULL AND number IN (NEW.number,NEW.external_id);
  UPDATE carts SET status='ordered', ordered_at=now(), back=left_at IS NOT NULL WHERE company_id=NEW.company_id AND contact_id=NEW.contact_id AND status IN ('open','left') AND created_at<=NEW.created_at;
  RETURN NEW;
END $$;
CREATE TRIGGER order_meets_site AFTER INSERT OR UPDATE OF contact_id ON orders FOR EACH ROW EXECUTE FUNCTION order_meets_site();

