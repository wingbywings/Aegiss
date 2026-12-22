export const recallReasons: Record<string, [string, string]> = {
  entity: ["实体命中", "Entity match"],
  alias: ["别名命中", "Alias match"],
  operation: ["子任务操作命中", "Intent operation match"],
  relation: ["属性或关系命中", "Relation match"],
  text: ["全文命中", "Text match"],
  character: ["字符相似度", "Character similarity"],
  semantic: ["语义相似度", "Semantic similarity"],
  graph: ["知识图关联", "Graph link"],
  version: ["指定版本", "Version lookup"],
};
