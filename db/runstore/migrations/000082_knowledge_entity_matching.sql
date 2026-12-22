-- Names of different entities explicitly recorded during review.
ALTER TABLE public.knowledge_versions
 ADD COLUMN IF NOT EXISTS distinct_names text[] NOT NULL DEFAULT '{}',
 ADD COLUMN IF NOT EXISTS object_distinct_names text[] NOT NULL DEFAULT '{}';

-- Remove occurrences of complete names while preserving adjacent words.
-- ASCII names use the same boundaries as knowledge_mentions. Other labels
-- (including CJK and URLs) are literal strings.
CREATE OR REPLACE FUNCTION public.knowledge_remove_names(input text, names text[])
RETURNS text LANGUAGE plpgsql IMMUTABLE STRICT PARALLEL SAFE AS $$
DECLARE result text := lower(input);
        label text;
BEGIN
 FOR label IN SELECT n FROM (SELECT DISTINCT lower(n) AS n FROM unnest(names) n WHERE n<>'') d
              ORDER BY length(n) DESC,n LOOP
  IF label ~ '^[a-z0-9_ ]+$' THEN
   result := regexp_replace(result,'(^|[^a-z0-9_])'||label||'(?=$|[^a-z0-9_])','\1 ','g');
  ELSE
   result := replace(result,label,' ');
  END IF;
 END LOOP;
 RETURN result;
END $$;
