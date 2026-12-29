-- Help pages: answers that customers find by themselves, on a page of the company, in the website chat and before they write a ticket.
CREATE TABLE help_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, code text NOT NULL UNIQUE, enabled boolean NOT NULL DEFAULT false, title text NOT NULL DEFAULT '', intro text NOT NULL DEFAULT '', lang text NOT NULL DEFAULT 'en',
  home_url text NOT NULL DEFAULT '', found boolean NOT NULL DEFAULT true, votes boolean NOT NULL DEFAULT true, contact boolean NOT NULL DEFAULT true, contact_url text NOT NULL DEFAULT '', feed_ai boolean NOT NULL DEFAULT true,
  chat_id bigint REFERENCES web_chats(id) ON DELETE SET NULL, old_days int NOT NULL DEFAULT 180 CHECK (old_days BETWEEN 0 AND 1000)
);
COMMENT ON COLUMN help_setup.feed_ai IS 'The AI answers from public articles, without a copy in its knowledge that somebody has to keep up to date';
CREATE TABLE help_topics (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL, slug text NOT NULL, about text NOT NULL DEFAULT '', icon text NOT NULL DEFAULT 'book', position int NOT NULL DEFAULT 0,
  parent_id bigint REFERENCES help_topics(id) ON DELETE SET NULL, names jsonb NOT NULL DEFAULT '{}', created_at timestamptz NOT NULL DEFAULT now(), UNIQUE (company_id, slug), CHECK (parent_id<>id)
);
COMMENT ON COLUMN help_topics.names IS 'The name in other languages, for example {"ur":"واپسی"}';
CREATE TABLE help_articles (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, name text NOT NULL DEFAULT '', slug text NOT NULL, summary text NOT NULL DEFAULT '', body text NOT NULL DEFAULT '', plain text NOT NULL DEFAULT '',
  topic_id bigint REFERENCES help_topics(id) ON DELETE SET NULL, lang text NOT NULL DEFAULT '', twin_id bigint REFERENCES help_articles(id) ON DELETE SET NULL, who text NOT NULL DEFAULT 'all' CHECK (who IN ('all','team')), alike text[] NOT NULL DEFAULT '{}', position int NOT NULL DEFAULT 0, pinned boolean NOT NULL DEFAULT false,
  state text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft','live','off')), live_at timestamptz, fresh_at timestamptz, checked_at timestamptz NOT NULL DEFAULT now(), next jsonb, note text NOT NULL DEFAULT '', words_n int NOT NULL DEFAULT 0,
  visits int NOT NULL DEFAULT 0, yes int NOT NULL DEFAULT 0, no int NOT NULL DEFAULT 0, ticket_id bigint REFERENCES tickets(id) ON DELETE SET NULL,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now(), alike_text text NOT NULL DEFAULT '',
  words tsvector GENERATED ALWAYS AS (setweight(to_tsvector('english',name),'A')||setweight(to_tsvector('simple',name),'A')||setweight(to_tsvector('english',alike_text),'A')||setweight(to_tsvector('simple',alike_text),'A')||setweight(to_tsvector('english',summary),'B')||setweight(to_tsvector('simple',summary),'B')||to_tsvector('english',plain)||to_tsvector('simple',plain)) STORED,
  UNIQUE (company_id, slug)
);
COMMENT ON COLUMN help_articles.who IS 'team: only people who are signed in to the panel can read it';
COMMENT ON COLUMN help_articles.alike IS 'Other words that customers use for the same thing';
COMMENT ON COLUMN help_articles.next IS 'Changes to an article that is online, before they go online themselves';
COMMENT ON COLUMN help_articles.checked_at IS 'When somebody last said that this is still right';
CREATE INDEX ON help_articles USING gin(words); CREATE INDEX ON help_articles(company_id, state, topic_id); CREATE INDEX ON help_articles(topic_id); CREATE INDEX ON help_articles(twin_id); CREATE INDEX ON help_articles(ticket_id);
CREATE TABLE help_versions (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, article_id bigint NOT NULL REFERENCES help_articles(id) ON DELETE CASCADE, name text NOT NULL, summary text NOT NULL DEFAULT '', body text NOT NULL, words int NOT NULL DEFAULT 0, user_id bigint REFERENCES users(id) ON DELETE SET NULL, online boolean NOT NULL DEFAULT false, at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON help_versions(article_id, id DESC);
CREATE TABLE help_moves (company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, slug text NOT NULL, article_id bigint NOT NULL REFERENCES help_articles(id) ON DELETE CASCADE, PRIMARY KEY (company_id, slug));
CREATE INDEX ON help_moves(article_id);
CREATE TABLE help_days (company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, article_id bigint NOT NULL REFERENCES help_articles(id) ON DELETE CASCADE, day date NOT NULL, place text NOT NULL DEFAULT 'page' CHECK (place IN ('page','chat','form','panel')), visits int NOT NULL DEFAULT 0, yes int NOT NULL DEFAULT 0, no int NOT NULL DEFAULT 0, PRIMARY KEY (article_id, day, place));
COMMENT ON COLUMN help_days.place IS 'Where it was read: the help pages, the website chat, or the form for a ticket';
CREATE INDEX ON help_days(company_id, day);
CREATE TABLE help_finds (company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, day date NOT NULL, q text NOT NULL, n int NOT NULL DEFAULT 1, found int NOT NULL DEFAULT 0, PRIMARY KEY (company_id, day, q));
COMMENT ON TABLE help_finds IS 'What people looked for, without who it was. found is 0 when there is no answer yet';
CREATE TABLE help_ways (company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, day date NOT NULL, asked int NOT NULL DEFAULT 0, wrote int NOT NULL DEFAULT 0, solved int NOT NULL DEFAULT 0, PRIMARY KEY (company_id, day));
COMMENT ON TABLE help_ways IS 'asked: went on to write to us. wrote: sent it. solved: found the answer in the form and did not send it';
CREATE TABLE help_notes (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, article_id bigint NOT NULL REFERENCES help_articles(id) ON DELETE CASCADE, good boolean NOT NULL DEFAULT false, text text NOT NULL, done boolean NOT NULL DEFAULT false, at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON help_notes(company_id, done, at DESC); CREATE INDEX ON help_notes(article_id);
ALTER TABLE web_chats ADD COLUMN help boolean NOT NULL DEFAULT true;
COMMENT ON COLUMN web_chats.help IS 'Visitors can look for an answer in the help pages before they write';
ALTER TABLE kb_sources DROP CONSTRAINT kb_sources_kind_check, ADD CONSTRAINT kb_sources_kind_check CHECK (kind IN ('article','qa','website','file','help')), ADD COLUMN help_id bigint UNIQUE REFERENCES help_articles(id) ON DELETE CASCADE;
UPDATE roles SET permissions=array_append(permissions,'help.edit') WHERE ('settings.edit'=ANY(permissions) OR 'webchat.edit'=ANY(permissions)) AND NOT 'help.edit'=ANY(permissions);

-- Files on people, companies, deals and own records. They are private: only who may see the record can open them.
CREATE TABLE record_files (
  id bigserial PRIMARY KEY, company_id bigint NOT NULL REFERENCES companies(id) ON DELETE CASCADE, contact_id bigint REFERENCES contacts(id) ON DELETE CASCADE, organization_id bigint REFERENCES organizations(id) ON DELETE CASCADE, deal_id bigint REFERENCES deals(id) ON DELETE CASCADE, record_id bigint REFERENCES records(id) ON DELETE CASCADE,
  name text NOT NULL, mime text NOT NULL DEFAULT 'application/octet-stream', size bigint NOT NULL DEFAULT 0, token text NOT NULL UNIQUE DEFAULT replace(gen_random_uuid()::text||gen_random_uuid()::text,'-',''), kind text NOT NULL DEFAULT '', note text NOT NULL DEFAULT '', ends_on date, told_on date,
  user_id bigint REFERENCES users(id) ON DELETE SET NULL, source text NOT NULL DEFAULT 'team', at timestamptz NOT NULL DEFAULT now(), CHECK (num_nonnulls(contact_id,organization_id,deal_id,record_id)=1)
);
COMMENT ON COLUMN record_files.ends_on IS 'Until when it counts, for example the end of a contract. The team hears about it before';
CREATE INDEX ON record_files(contact_id); CREATE INDEX ON record_files(organization_id); CREATE INDEX ON record_files(deal_id); CREATE INDEX ON record_files(record_id); CREATE INDEX ON record_files(company_id, at DESC); CREATE INDEX ON record_files(ends_on) WHERE ends_on IS NOT NULL;
ALTER TABLE companies ADD COLUMN files_mb int NOT NULL DEFAULT 5000 CHECK (files_mb BETWEEN 0 AND 10000000), ADD COLUMN file_days int NOT NULL DEFAULT 14 CHECK (file_days BETWEEN 0 AND 365);
COMMENT ON COLUMN companies.files_mb IS 'How much space the files on records may take. 0: no files';

-- Messages on the voicemail as text.
CREATE TABLE voicemail_setup (
  company_id bigint PRIMARY KEY REFERENCES companies(id) ON DELETE CASCADE, enabled boolean NOT NULL DEFAULT false, sum_up boolean NOT NULL DEFAULT true, hide_numbers boolean NOT NULL DEFAULT true, language text NOT NULL DEFAULT '', urgent text NOT NULL DEFAULT '', queue_people boolean NOT NULL DEFAULT true
);
COMMENT ON COLUMN voicemail_setup.urgent IS 'What the company calls urgent, in its own words';
ALTER TABLE recordings ADD COLUMN text_state text NOT NULL DEFAULT '' CHECK (text_state IN ('','waiting','done','failed')), ADD COLUMN text_tries int NOT NULL DEFAULT 0, ADD COLUMN text_next timestamptz, ADD COLUMN text_error text NOT NULL DEFAULT '', ADD COLUMN words text NOT NULL DEFAULT '',
  ADD COLUMN gist text NOT NULL DEFAULT '', ADD COLUMN wants text NOT NULL DEFAULT '', ADD COLUMN call_back text NOT NULL DEFAULT '', ADD COLUMN urgent boolean NOT NULL DEFAULT false, ADD COLUMN told_at timestamptz, ADD COLUMN done_at timestamptz, ADD COLUMN done_by bigint REFERENCES users(id) ON DELETE SET NULL;
CREATE INDEX ON recordings(text_next) WHERE text_state='waiting';
COMMENT ON COLUMN recordings.done_at IS 'When somebody took care of the message';
