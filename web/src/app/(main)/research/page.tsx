"use client";

import { Suspense, useEffect } from "react";

import { useRouter, useSearchParams } from "next/navigation";

function ResearchRedirectInner() {
  const router = useRouter();
  const params = useSearchParams();
  const project = params.get("project");
  useEffect(() => {
    router.replace(project ? `/tasks/?project=${encodeURIComponent(project)}` : "/tasks/");
  }, [project, router]);
  return null;
}

export default function ResearchRedirectPage() {
  return (
    <Suspense>
      <ResearchRedirectInner />
    </Suspense>
  );
}
