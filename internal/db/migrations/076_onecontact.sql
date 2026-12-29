-- One rule for "who is this": every module finds a person in the same way.
-- The second phone number counts like the first one, so it is kept in the same form too.
ALTER TABLE contacts ADD COLUMN alt_norm text NOT NULL DEFAULT '';
CREATE FUNCTION contact_alt() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
  NEW.alt_norm := CASE WHEN btrim(NEW.alt_phone)='' THEN '' ELSE coalesce(company_phone(NEW.company_id,NEW.alt_phone),'') END;
  RETURN NEW;
END $$;
CREATE TRIGGER contact_alt BEFORE INSERT OR UPDATE OF alt_phone ON contacts FOR EACH ROW EXECUTE FUNCTION contact_alt();
UPDATE contacts SET alt_norm=coalesce(company_phone(company_id,alt_phone),'') WHERE alt_phone<>'';
CREATE INDEX ON contacts(company_id, alt_norm) WHERE alt_norm<>'';

-- find_contact: first the phone number, then the second number, then the address. The address counts only while one side has no phone
-- number: families and offices share addresses, and two numbers may well be two people.
CREATE FUNCTION find_contact(co bigint, ph text, mail text DEFAULT '') RETURNS bigint LANGUAGE sql STABLE AS $$
  SELECT coalesce(
    (SELECT id FROM contacts WHERE company_id=co AND coalesce(ph,'')<>'' AND phone_norm=ph ORDER BY id LIMIT 1),
    (SELECT id FROM contacts WHERE company_id=co AND coalesce(ph,'')<>'' AND alt_norm<>'' AND alt_norm=ph ORDER BY id LIMIT 1),
    (SELECT id FROM contacts WHERE company_id=co AND coalesce(mail,'')<>'' AND lower(email)=lower(mail) AND (coalesce(ph,'')='' OR phone_norm='') ORDER BY id LIMIT 1)) $$;
CREATE INDEX ON contacts(company_id, lower(email));
