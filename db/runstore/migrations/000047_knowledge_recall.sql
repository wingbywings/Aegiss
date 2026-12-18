-- Alias declarations belong to the reviewed version. Withdrawal or correction
-- must also retire its declarations, without changing historical receipts.
ALTER TABLE public.knowledge_versions
    ADD COLUMN aliases text[] NOT NULL DEFAULT '{}' CHECK (cardinality(aliases)<=12),
    ADD COLUMN object_aliases text[] NOT NULL DEFAULT '{}' CHECK (cardinality(object_aliases)<=12);
ALTER TABLE public.knowledge_uses ADD COLUMN reason jsonb;
