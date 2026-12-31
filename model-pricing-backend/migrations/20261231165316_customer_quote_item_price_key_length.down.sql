DO $$
BEGIN
    LOCK TABLE public.customer_quote_item IN ACCESS EXCLUSIVE MODE;

    IF EXISTS (
        SELECT 1 FROM public.customer_quote_item
        WHERE char_length(price_item_key) > 32
    ) THEN
        RAISE EXCEPTION 'Cannot reduce customer_quote_item.price_item_key to 32 characters while longer keys exist';
    END IF;

    ALTER TABLE public.customer_quote_item
        ALTER COLUMN price_item_key TYPE varchar(32);
END;
$$;
