DROP TRIGGER IF EXISTS initialize_access_lines_on_approval ON public.operation_log;
DROP FUNCTION IF EXISTS public.initialize_access_lines_on_approval();
DROP FUNCTION IF EXISTS public.initialize_approved_resource_access_line(bigint, bigint, bigint);
ALTER TABLE public.test_job DROP COLUMN IF EXISTS access_line_version_id;
DROP TABLE IF EXISTS public.resource_access_line_version;
DROP TABLE IF EXISTS public.resource_access_line;
