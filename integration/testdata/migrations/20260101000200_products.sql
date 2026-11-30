CREATE TABLE shop.products (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name text NOT NULL CHECK (name <> ''),
  note text DEFAULT 'a;b',
  updated_at timestamptz NOT NULL DEFAULT now()
);
/* a block comment; with a semicolon */
CREATE FUNCTION shop.touch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.updated_at := now(); -- inline; comment
  RETURN NEW;
END;
$$;
CREATE TRIGGER products_touch BEFORE UPDATE ON shop.products
  FOR EACH ROW EXECUTE FUNCTION shop.touch();
