-- Add 'wallet' as a first-class domain artifact kind for shared sandbox wallets (.bgwkey).
CREATE OR REPLACE FUNCTION public.artifact_default_kind(source_path text) RETURNS text
 LANGUAGE sql IMMUTABLE STRICT AS $$
 SELECT CASE
   WHEN source_path ~* '[.]bgwkey$' THEN 'wallet'
   WHEN source_path ~* '[.](md|markdown|mdx|txt|pdf|docx?|rtf|odt|pptx?|odp|html?|rst|epub)$'
     OR source_path ~* '(^|/)(readme|license|changelog|report)$'
     THEN 'material'
   ELSE 'file'
 END
$$;
ALTER TABLE public.domain_artifacts DROP CONSTRAINT IF EXISTS domain_artifacts_kind_check;
ALTER TABLE public.domain_artifacts ADD CONSTRAINT domain_artifacts_kind_check
 CHECK (kind IN ('material','file','wallet'));
