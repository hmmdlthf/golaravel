DO $do$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM shop.products WHERE name = 'it''s') THEN
    INSERT INTO shop.products (name) VALUES ('it''s');
  END IF;
END
$do$;
CREATE OR REPLACE VIEW shop.product_names AS
  SELECT name FROM shop.products ORDER BY name;
CREATE FUNCTION shop.add(a int, b int) RETURNS int
  LANGUAGE sql IMMUTABLE
  BEGIN ATOMIC
    SELECT a + b;
  END;
