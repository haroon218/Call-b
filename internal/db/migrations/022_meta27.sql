-- Graph API v27.0: similar audiences have no country of their own any more, and Meta can check phone numbers in lead forms.
ALTER TABLE ad_audiences DROP COLUMN country;
ALTER TABLE lead_forms ADD COLUMN check_phone boolean NOT NULL DEFAULT false;
