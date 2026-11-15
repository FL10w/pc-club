-- Existing databases: B06 allows zero-priced products as well as positive prices.
-- No tables, data, stock triggers or order constraints are replaced.
BEGIN;

ALTER TABLE public.products
    DROP CONSTRAINT IF EXISTS products_price_check,
    ADD CONSTRAINT products_price_check CHECK (price >= 0);

COMMIT;
