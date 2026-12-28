-- The blog: articles with topics and authors, what was written before, where readers came from, and who left their name.
CREATE TABLE blog_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, code text NOT NULL UNIQUE, title text NOT NULL DEFAULT '', intro text NOT NULL DEFAULT '', lang text NOT NULL DEFAULT 'en',
  per_page int NOT NULL DEFAULT 12 CHECK (per_page BETWEEN 3 AND 60), show_author boolean NOT NULL DEFAULT true, show_date boolean NOT NULL DEFAULT true, show_share boolean NOT NULL DEFAULT true,
  form_id bigint REFERENCES web_forms(id) ON DELETE SET NULL, form_title text NOT NULL DEFAULT '', form_text text NOT NULL DEFAULT '', form_button text NOT NULL DEFAULT '', home_url text NOT NULL DEFAULT '',
  found boolean NOT NULL DEFAULT true, ai_read boolean NOT NULL DEFAULT true,
  mail_new text NOT NULL DEFAULT 'off' CHECK (mail_new IN ('off','draft','send')), mail_when text NOT NULL DEFAULT 'each' CHECK (mail_when IN ('each','week')), mail_day int NOT NULL DEFAULT 1 CHECK (mail_day BETWEEN 1 AND 7), mail_hour int NOT NULL DEFAULT 10 CHECK (mail_hour BETWEEN 0 AND 23),
  mail_segment_id bigint REFERENCES segments(id) ON DELETE SET NULL, mail_topic_id bigint REFERENCES topics(id) ON DELETE SET NULL, mail_by bigint REFERENCES users(id) ON DELETE SET NULL, mail_week date, mail_note text NOT NULL DEFAULT ''
);
COMMENT ON COLUMN blog_setup.code IS 'The address of the blog on the platform. On the own domain of a company it is not needed';
COMMENT ON COLUMN blog_setup.ai_read IS 'Whether programs of AI companies may read the blog';
CREATE TABLE blog_authors (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, slug text NOT NULL, role text NOT NULL DEFAULT '', about text NOT NULL DEFAULT '', picture text NOT NULL DEFAULT '', url text NOT NULL DEFAULT '',
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, slug)
);
CREATE TABLE blog_topics (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, slug text NOT NULL, about text NOT NULL DEFAULT '', position int NOT NULL DEFAULT 0, main_id bigint, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, slug)
);
COMMENT ON COLUMN blog_topics.main_id IS 'The long article that covers the whole topic. The others lead to it';
CREATE TABLE blog_posts (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL DEFAULT '', slug text NOT NULL, summary text NOT NULL DEFAULT '', body text NOT NULL DEFAULT '', picture text NOT NULL DEFAULT '', picture_alt text NOT NULL DEFAULT '',
  state text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft','planned','live','off')), publish_at timestamptz, live_at timestamptz, fresh_at timestamptz,
  author_id bigint REFERENCES blog_authors(id) ON DELETE SET NULL, topic_id bigint REFERENCES blog_topics(id) ON DELETE SET NULL, tags text[] NOT NULL DEFAULT '{}', lang text NOT NULL DEFAULT '', twin_id bigint REFERENCES blog_posts(id) ON DELETE SET NULL,
  word text NOT NULL DEFAULT '', seo_title text NOT NULL DEFAULT '', seo_about text NOT NULL DEFAULT '', first_url text NOT NULL DEFAULT '', hidden boolean NOT NULL DEFAULT false, pinned boolean NOT NULL DEFAULT false, form_id bigint REFERENCES web_forms(id) ON DELETE SET NULL, no_form boolean NOT NULL DEFAULT false,
  words int NOT NULL DEFAULT 0, score int NOT NULL DEFAULT 0, visits int NOT NULL DEFAULT 0, reads int NOT NULL DEFAULT 0, leads int NOT NULL DEFAULT 0, came_from text NOT NULL DEFAULT '', mailed_at timestamptz, note text NOT NULL DEFAULT '', next jsonb, say_fresh boolean NOT NULL DEFAULT false,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, slug)
);
COMMENT ON COLUMN blog_posts.fresh_at IS 'When the article was made new, which readers and search engines see';
COMMENT ON COLUMN blog_posts.next IS 'Changes to an article that is online, before they go online themselves';
COMMENT ON COLUMN blog_posts.word IS 'What people search when they should find this article';
COMMENT ON COLUMN blog_posts.first_url IS 'Where the same text stood first, if not here';
COMMENT ON COLUMN blog_posts.came_from IS 'The address that it was brought over from';
CREATE INDEX ON blog_posts(company_id, state, live_at DESC);
CREATE INDEX ON blog_posts(publish_at) WHERE state='planned';
CREATE INDEX ON blog_posts(topic_id); CREATE INDEX ON blog_posts(author_id); CREATE INDEX ON blog_posts(twin_id);
CREATE UNIQUE INDEX ON blog_posts(company_id, came_from) WHERE came_from<>'';
ALTER TABLE blog_topics ADD FOREIGN KEY (main_id) REFERENCES blog_posts(id) ON DELETE SET NULL;
CREATE TABLE blog_versions (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, post_id bigint NOT NULL REFERENCES blog_posts(id) ON DELETE CASCADE, name text NOT NULL, summary text NOT NULL DEFAULT '', body text NOT NULL, words int NOT NULL DEFAULT 0, user_id bigint REFERENCES users(id) ON DELETE SET NULL, online boolean NOT NULL DEFAULT false, at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON blog_versions(post_id, id DESC);
CREATE TABLE blog_moves (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, slug text NOT NULL, post_id bigint REFERENCES blog_posts(id) ON DELETE CASCADE, url text NOT NULL DEFAULT '', used int NOT NULL DEFAULT 0, created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, slug), CHECK ((post_id IS NULL)<>(url=''))
);
COMMENT ON TABLE blog_moves IS 'Old addresses, and where they lead now';
CREATE TABLE blog_days (
  company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, post_id bigint NOT NULL REFERENCES blog_posts(id) ON DELETE CASCADE, day date NOT NULL, way text NOT NULL, source text NOT NULL DEFAULT '', visits int NOT NULL DEFAULT 0, reads int NOT NULL DEFAULT 0, leads int NOT NULL DEFAULT 0, PRIMARY KEY (post_id, day, way, source)
);
CREATE INDEX ON blog_days(company_id, day);
CREATE TABLE blog_leads (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, post_id bigint NOT NULL REFERENCES blog_posts(id) ON DELETE CASCADE, contact_id bigint NOT NULL REFERENCES contacts(id) ON DELETE CASCADE, at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON blog_leads(post_id, at); CREATE INDEX ON blog_leads(contact_id); CREATE INDEX ON blog_leads(company_id, at);
CREATE TABLE blog_imports (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, url text NOT NULL, live boolean NOT NULL DEFAULT false, state text NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting','working','done','failed')), kind text NOT NULL DEFAULT '', page int NOT NULL DEFAULT 1,
  total int NOT NULL DEFAULT 0, made int NOT NULL DEFAULT 0, known int NOT NULL DEFAULT 0, pictures int NOT NULL DEFAULT 0, problem text NOT NULL DEFAULT '', user_id bigint REFERENCES users(id) ON DELETE SET NULL, at timestamptz NOT NULL DEFAULT now(), beat_at timestamptz, done_at timestamptz
);
CREATE UNIQUE INDEX ON blog_imports(company_id) WHERE state IN ('waiting','working');

ALTER TABLE mkt_parts DROP CONSTRAINT mkt_parts_kind_check, ADD CONSTRAINT mkt_parts_kind_check CHECK (kind IN ('campaign','broadcast','series','ad','post','link','form','coupon','utm','source','event','article'));
ALTER TABLE mkt_checks DROP CONSTRAINT mkt_checks_kind_check, ADD CONSTRAINT mkt_checks_kind_check CHECK (kind IN ('campaign','broadcast','post','article'));
CREATE OR REPLACE VIEW mkt_touches WITH (security_invoker=true) AS
  SELECT company_id,contact_id,source AS kind,source_id::text AS ref,at FROM touches WHERE source IN ('campaign','broadcast','series') AND source_id IS NOT NULL
  UNION ALL SELECT company_id,contact_id,'link',link_id::text,link_at FROM conversations WHERE link_id IS NOT NULL AND link_at IS NOT NULL
  UNION ALL SELECT v.company_id,v.contact_id,'ad',coalesce((SELECT i.ad_campaign_id::text FROM ad_items i WHERE i.company_id=v.company_id AND i.external_id=v.context->'ad'->>'source_id' LIMIT 1),'?'),v.ad_at FROM conversations v WHERE v.ad_at IS NOT NULL
  UNION ALL SELECT l.company_id,l.contact_id,'ad',coalesce((SELECT i.ad_campaign_id::text FROM ad_items i WHERE i.company_id=l.company_id AND i.external_id=l.ad LIMIT 1),(SELECT c.id::text FROM ad_campaigns c WHERE c.company_id=l.company_id AND c.name=l.campaign LIMIT 1),'?'),l.filled_at FROM ad_leads l
  UNION ALL SELECT v.company_id,r.contact_id,CASE WHEN v.outreach_id IS NOT NULL THEN 'campaign' WHEN v.campaign<>'' THEN 'utm' ELSE 'source' END,coalesce(v.outreach_id::text,nullif(lower(v.campaign),''),nullif(lower(v.source),''),v.way),v.started_at FROM visits v JOIN visitors r ON r.id=v.visitor_id WHERE v.way NOT IN ('','direct')
  UNION ALL SELECT company_id,contact_id,'form',form_id::text,at FROM form_fills WHERE form_id IS NOT NULL
  UNION ALL SELECT u.company_id,u.contact_id,'coupon',u.coupon_id::text,u.at-interval '1 hour' FROM coupon_uses u JOIN coupon_codes c ON c.id=u.code_id AND c.shared
  UNION ALL SELECT company_id,contact_id,'event',event_id::text,CASE WHEN source='page' THEN created_at ELSE came_at END FROM mkt_event_people WHERE contact_id IS NOT NULL AND state<>'cancelled' AND (source='page' OR came_at IS NOT NULL)
  UNION ALL SELECT company_id,contact_id,'event',event_id::text,came_at FROM mkt_event_people WHERE contact_id IS NOT NULL AND came_at IS NOT NULL AND source='page'
  UNION ALL SELECT company_id,contact_id,'article',post_id::text,at FROM blog_leads;
