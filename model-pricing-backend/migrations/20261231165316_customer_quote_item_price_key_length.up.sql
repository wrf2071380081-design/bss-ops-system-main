DO $$
DECLARE
    key_type text;
BEGIN
    LOCK TABLE public.customer_quote_item IN ACCESS EXCLUSIVE MODE;

    SELECT format_type(atttypid, atttypmod) INTO key_type
    FROM pg_attribute
    WHERE attrelid = 'public.customer_quote_item'::regclass
      AND attname = 'price_item_key' AND NOT attisdropped;

    IF key_type = 'character varying(32)' THEN
        ALTER TABLE public.customer_quote_item
            ALTER COLUMN price_item_key TYPE varchar(128);
    ELSIF key_type IS DISTINCT FROM 'character varying(128)' THEN
        RAISE EXCEPTION 'Unexpected type for customer_quote_item.price_item_key: %', key_type;
    END IF;
END;
$$;
