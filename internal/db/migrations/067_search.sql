-- Being found: numbers from Google Search Console, which pages are in Google, telling other search engines, a check of the website, programs that read the blog.
CREATE TABLE seo_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, google_code text NOT NULL DEFAULT '', bing_code text NOT NULL DEFAULT '',
  tell boolean NOT NULL DEFAULT true, tell_key text NOT NULL DEFAULT replace(gen_random_uuid()::text,'-',''),
  site_url text NOT NULL DEFAULT '', most int NOT NULL DEFAULT 200 CHECK (most BETWEEN 10 AND 1000), every text NOT NULL DEFAULT 'off' CHECK (every IN ('off','week','month')), skip text[] NOT NULL DEFAULT '{}', warn_ids bigint[] NOT NULL DEFAULT '{}'
);
COMMENT ON COLUMN seo_setup.google_code IS 'The word with which Google sees that the blog belongs to the company';
COMMENT ON COLUMN seo_setup.tell IS 'Whether Bing and the others hear of new and changed articles at once (IndexNow)';
COMMENT ON COLUMN seo_setup.warn_ids IS 'Who gets a notice when fewer people come, or when the check finds something new';
CREATE TABLE seo_sites (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, login_id bigint REFERENCES net_logins(id) ON DELETE SET NULL, url text NOT NULL, level text NOT NULL DEFAULT '', enabled boolean NOT NULL DEFAULT false,
  synced_to date, back_to date, unsure_from date, synced_at timestamptz, pairs_at timestamptz, next_at timestamptz, tries int NOT NULL DEFAULT 0, problem text NOT NULL DEFAULT '', maps jsonb NOT NULL DEFAULT '[]', warned_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, url)
);
COMMENT ON COLUMN seo_sites.back_to IS 'How far back the numbers go so far';
COMMENT ON COLUMN seo_sites.unsure_from IS 'From this day on Google still counts';
CREATE INDEX ON seo_sites(next_at) WHERE enabled; CREATE INDEX ON seo_sites(login_id);
-- One row for each day and thing: the whole website, a word, a page, a country, a kind of device; and the same for the answers of the AI of Google.
CREATE TABLE seo_facts (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, site_id bigint NOT NULL REFERENCES seo_sites(id) ON DELETE CASCADE, kind text NOT NULL CHECK (kind IN ('day','word','page','country','device','ai','aipage')), day date NOT NULL, name text NOT NULL DEFAULT '',
  clicks int NOT NULL DEFAULT 0, shown int NOT NULL DEFAULT 0, place real NOT NULL DEFAULT 0, PRIMARY KEY (site_id, kind, day, name)
);
CREATE INDEX ON seo_facts(site_id, kind, name, day) WHERE kind IN ('word','page');
COMMENT ON COLUMN seo_facts.place IS 'The average place in the list of results; 1 is the top';
-- Which word leads to which page, in the last four weeks.
CREATE TABLE seo_pairs (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, site_id bigint NOT NULL REFERENCES seo_sites(id) ON DELETE CASCADE, word text NOT NULL, page text NOT NULL, clicks int NOT NULL, shown int NOT NULL, place real NOT NULL, PRIMARY KEY (site_id, word, page)
);
CREATE INDEX ON seo_pairs(site_id, page);
CREATE TABLE seo_watch (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, site_id bigint NOT NULL REFERENCES seo_sites(id) ON DELETE CASCADE, word text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (site_id, word)
);
-- What Google says about single pages.
CREATE TABLE seo_index (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, site_id bigint NOT NULL REFERENCES seo_sites(id) ON DELETE CASCADE, url text NOT NULL, state text NOT NULL CHECK (state IN ('in','out','unknown')), reason text NOT NULL DEFAULT '', crawled_at timestamptz, google_url text NOT NULL DEFAULT '', link text NOT NULL DEFAULT '',
  rich text[] NOT NULL DEFAULT '{}', rich_bad int NOT NULL DEFAULT 0, since timestamptz NOT NULL DEFAULT now(), checked_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (site_id, url)
);
CREATE TABLE seo_tells (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, url text NOT NULL, at timestamptz NOT NULL DEFAULT now(), next_at timestamptz, tries int NOT NULL DEFAULT 0, state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting','done','failed')), problem text NOT NULL DEFAULT ''
);
CREATE INDEX ON seo_tells(company_id, id DESC); CREATE UNIQUE INDEX ON seo_tells(company_id, url) WHERE state='waiting';
CREATE TABLE seo_bots (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, day date NOT NULL, bot text NOT NULL, visits int NOT NULL DEFAULT 0, last_at timestamptz NOT NULL DEFAULT now(), PRIMARY KEY (company_id, bot, day)
);
COMMENT ON TABLE seo_bots IS 'Programs of search engines and AI companies that read the blog';
CREATE TABLE seo_checks (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, url text NOT NULL, most int NOT NULL, state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting','working','done','failed','stopped')), problem text NOT NULL DEFAULT '', pages int NOT NULL DEFAULT 0, seen int NOT NULL DEFAULT 0, score int, more boolean NOT NULL DEFAULT false,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, at timestamptz NOT NULL DEFAULT now(), beat_at timestamptz, done_at timestamptz
);
CREATE INDEX ON seo_checks(company_id, id DESC); CREATE UNIQUE INDEX ON seo_checks(company_id) WHERE state IN ('waiting','working');
CREATE TABLE seo_check_pages (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, check_id bigint NOT NULL REFERENCES seo_checks(id) ON DELETE CASCADE, url text NOT NULL, code int NOT NULL, ms int NOT NULL DEFAULT 0, size int NOT NULL DEFAULT 0, title text NOT NULL DEFAULT '', about text NOT NULL DEFAULT '', h1 text NOT NULL DEFAULT '',
  words int NOT NULL DEFAULT 0, deep int NOT NULL DEFAULT 0, links_in int NOT NULL DEFAULT 0, links_out int NOT NULL DEFAULT 0, in_map boolean NOT NULL DEFAULT false, found boolean NOT NULL DEFAULT true, moved_to text NOT NULL DEFAULT '', problems int NOT NULL DEFAULT 0, UNIQUE (check_id, url)
);
COMMENT ON COLUMN seo_check_pages.found IS 'Whether search engines may show the page';
CREATE TABLE seo_check_finds (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, check_id bigint NOT NULL REFERENCES seo_checks(id) ON DELETE CASCADE, kind text NOT NULL, page_id bigint REFERENCES seo_check_pages(id) ON DELETE CASCADE, note text NOT NULL DEFAULT '', url text NOT NULL DEFAULT ''
);
CREATE INDEX ON seo_check_finds(check_id, kind); CREATE INDEX ON seo_check_finds(page_id);
