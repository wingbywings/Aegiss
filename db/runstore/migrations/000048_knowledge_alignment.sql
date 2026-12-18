-- Open vocabulary. Keys are for comparison, never a whitelist of valid descriptions.
ALTER TABLE public.knowledge_versions
 ADD COLUMN IF NOT EXISTS scope jsonb NOT NULL DEFAULT '{}' CHECK(jsonb_typeof(scope)='object'),
 ADD COLUMN IF NOT EXISTS starts_at timestamptz;

CREATE OR REPLACE FUNCTION public.knowledge_key(family text, label text) RETURNS text
LANGUAGE plpgsql IMMUTABLE STRICT PARALLEL SAFE AS $$
DECLARE term text := lower(btrim(regexp_replace(label,'[[:space:]]+',' ','g')));
BEGIN
 IF family='kind' THEN
  RETURN CASE term
    WHEN '人' THEN 'person' WHEN '人员' THEN 'person' WHEN '组织' THEN 'organization'
    WHEN '项目' THEN 'project' WHEN '系统' THEN 'system' WHEN '服务' THEN 'service'
    WHEN '工具' THEN 'tool' WHEN '文档' THEN 'document' WHEN '报表' THEN 'report'
    WHEN '数据集' THEN 'dataset' WHEN '指标' THEN 'metric' WHEN '流程' THEN 'process'
    WHEN '规则' THEN 'rule' WHEN '方法' THEN 'method' WHEN '概念' THEN 'concept'
    ELSE term END;
 END IF;
 RETURN CASE term
    WHEN '依赖' THEN 'depends_on' WHEN '依赖于' THEN 'depends_on' WHEN 'depends on' THEN 'depends_on'
    WHEN '使用' THEN 'uses' WHEN '属于' THEN 'belongs_to' WHEN '隶属于' THEN 'belongs_to'
    WHEN '数据源' THEN 'data_source' WHEN '数据来源' THEN 'data_source' WHEN 'data source' THEN 'data_source'
    WHEN '计算方式' THEN 'calculation_method' WHEN '计算方法' THEN 'calculation_method' WHEN 'calculation method' THEN 'calculation_method'
    WHEN '默认格式' THEN 'default_format' WHEN '默认输出格式' THEN 'default_format' WHEN 'default format' THEN 'default_format'
    WHEN '语言偏好' THEN 'preferred_language' WHEN '偏好语言' THEN 'preferred_language'
    WHEN '必要条件' THEN 'requires' WHEN '不兼容' THEN 'incompatible_with'
    WHEN '失败原因' THEN 'failure_cause' WHEN '解决方案' THEN 'solution'
    ELSE term END;
END $$;

CREATE INDEX IF NOT EXISTS knowledge_normal_entity ON public.knowledge_entities
 (project_id,canonical,public.knowledge_key('kind',kind));
CREATE INDEX IF NOT EXISTS knowledge_normal_relation ON public.knowledge_versions
 (project_id,subject_id,public.knowledge_key('relation',predicate)) WHERE state='verified';

-- Historical equivalent type spellings share a graph node. Keep both original
-- rows, all immutable version FKs and all usage receipts unchanged.
ALTER TABLE public.knowledge_entities ADD COLUMN IF NOT EXISTS aligned_id bigint;
WITH representatives AS (
 SELECT id,min(id) OVER(PARTITION BY project_id,canonical,public.knowledge_key('kind',kind)) AS preferred
 FROM public.knowledge_entities
)
UPDATE public.knowledge_entities e SET aligned_id=r.preferred
FROM representatives r WHERE r.id=e.id AND e.id<>r.preferred;

-- Match hard conditions only against the task / conversation, never model search terms.
CREATE OR REPLACE FUNCTION public.knowledge_in_scope(context_text text, required_word text, rules jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE AS $$
 SELECT (required_word='' OR public.knowledge_mentions(context_text,required_word))
 AND NOT EXISTS (SELECT FROM jsonb_array_elements_text(rules->'exclude') e WHERE public.knowledge_mentions(context_text,e))
 AND NOT EXISTS (SELECT FROM jsonb_array_elements_text(rules->'require_all') e WHERE NOT public.knowledge_mentions(context_text,e))
 AND (coalesce(jsonb_array_length(rules->'require_any'),0)=0
      OR EXISTS (SELECT FROM jsonb_array_elements_text(rules->'require_any') e WHERE public.knowledge_mentions(context_text,e)))
$$;

-- Keep the original projection order for views depending on knowledge_live.
-- Old versions acquire comparison keys without changing identifiers or evidence.
CREATE OR REPLACE VIEW public.knowledge_live AS
WITH classified AS NOT MATERIALIZED (
 SELECT k.id,k.project_id,k.prior,k.version,coalesce(s.aligned_id,k.subject_id) AS subject_id,
        coalesce(o.aligned_id,k.object_id) AS object_id,k.predicate,k.category,k.body,k.applies,k.evidence,
        k.expires_at,k.source_task,k.source_node,k.artifact_id,k.state,k.created_at,k.decided_at,k.features,
        s.kind,s.label AS subject,o.kind AS object_kind,o.label AS object,
        CASE WHEN k.state<>'verified' THEN k.state
             WHEN k.category='exception' THEN 'private'
             WHEN k.expires_at<=now() THEN 'expired'
             WHEN k.starts_at>now() THEN 'scheduled'
             WHEN a.withdrawn_at IS NOT NULL OR
                 (k.source_node IS NOT NULL AND (n.state<>'confirmed' OR n.kind<>'fact')) THEN 'invalid'
             ELSE 'active' END AS availability,
        k.scope,k.starts_at,public.knowledge_key('relation',k.predicate) AS relation_key,
        k.scope - ARRAY['task_types','scenarios','operations'] AS conditions
 FROM public.knowledge_versions k
 LEFT JOIN public.knowledge_entities s ON (s.project_id,s.id)=(k.project_id,k.subject_id)
 LEFT JOIN public.knowledge_entities o ON (o.project_id,o.id)=(k.project_id,k.object_id)
 LEFT JOIN public.domain_artifacts a ON (a.project_id,a.id)=(k.project_id,k.artifact_id)
 LEFT JOIN public.exploration_nodes n ON (n.exploration_id,n.id)=(k.source_task,k.source_node)
)
SELECT k.id,k.project_id,k.prior,k.version,k.subject_id,k.object_id,k.predicate,k.category,k.body,k.applies,k.evidence,
       k.expires_at,k.source_task,k.source_node,k.artifact_id,k.state,k.created_at,k.decided_at,k.features,
       k.kind,k.subject,k.object_kind,k.object,k.availability,
 CASE WHEN k.availability='active' AND EXISTS (
    SELECT 1 FROM classified x
    WHERE x.project_id=k.project_id AND x.subject_id=k.subject_id AND x.availability='active'
      AND x.relation_key=k.relation_key AND x.conditions=k.conditions
      AND (lower(x.applies)=lower(k.applies) OR x.applies='' OR k.applies='')
      AND (x.body,x.object_id) IS DISTINCT FROM (k.body,k.object_id)
 ) THEN 'conflict' ELSE k.availability END AS status,
 k.scope,k.starts_at,k.relation_key,k.conditions
FROM classified k;
