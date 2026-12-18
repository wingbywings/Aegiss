import { createExploration, type Exploration, runtimeFetch } from "@/lib/runtime-api";

export type TaskFile = {
  path: string;
  size: number;
  type: string;
  text_path?: string;
  warning?: string;
};

function form(files: File[]) {
  const body = new FormData();
  for (const file of files) body.append("files", file);
  return body;
}

export function createTaskWithFiles(payload: Parameters<typeof createExploration>[0], files: File[]) {
  if (!files.length) return createExploration(payload);
  const body = form(files);
  body.append("task", JSON.stringify(payload));
  return runtimeFetch<Exploration>("/api/v1/explorations", { method: "POST", body });
}

export function appendTaskFiles(id: number, dir: string, files: File[]) {
  return runtimeFetch<{ files: TaskFile[]; status: string }>(
    `/api/v1/explorations/${id}/files/upload?path=${encodeURIComponent(dir)}`,
    { method: "POST", body: form(files) },
  );
}
