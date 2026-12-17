-- 000020 expects a specific historical demo snapshot absent from 000013/14.
-- Only run in the private, newly initialized PostgreSQL cluster, before 000020.
INSERT INTO model_sku (id, vendor_id, family_id, sku_code, model_type, native_currency,
                       verify_status, lifecycle_status)
OVERRIDING SYSTEM VALUE
SELECT 40, vendor_id, family_id, 'gpt-5-chat', model_type, native_currency,
       verify_status, lifecycle_status
FROM model_sku WHERE sku_code = 'gpt-5-2026-04-11';
SELECT setval(pg_get_serial_sequence('model_sku','id'), 40);

INSERT INTO quote_sheet (id, supplier_id, version_no, status, valid_from, valid_to)
OVERRIDING SYSTEM VALUE VALUES
  (27, 1, 1, 'EFFECTIVE', now() - interval '4 days', now() + interval '1 year'),
  (29, 2, 1, 'EFFECTIVE', now(), now() + interval '1 year');
SELECT setval(pg_get_serial_sequence('quote_sheet','id'), 29);

INSERT INTO quote_item (id, quote_sheet_id, sku_id, currency)
OVERRIDING SYSTEM VALUE VALUES (39, 27, 40, 'USD');
SELECT setval(pg_get_serial_sequence('quote_item','id'), 39);
INSERT INTO quote_component (quote_item_id, component_type, unit_price)
VALUES (39, 'input', 2.50);
