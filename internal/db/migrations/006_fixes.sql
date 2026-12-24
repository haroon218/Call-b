-- Orders outlive their store. Their number is unique per store, so mark it before the link goes away.
CREATE FUNCTION store_gone() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  UPDATE orders SET external_id = external_id || ' (store ' || OLD.id || ')', store_id = NULL WHERE store_id = OLD.id;
  RETURN OLD;
END $$;
CREATE TRIGGER store_gone BEFORE DELETE ON stores FOR EACH ROW EXECUTE FUNCTION store_gone();
