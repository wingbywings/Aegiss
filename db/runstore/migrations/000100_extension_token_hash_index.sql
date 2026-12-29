CREATE UNIQUE INDEX IF NOT EXISTS domain_extensions_token_hash_idx
  ON public.domain_extensions(token_hash)
  WHERE token_hash IS NOT NULL;
