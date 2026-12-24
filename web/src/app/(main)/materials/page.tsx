"use client";

import { useEffect } from "react";

import { useRouter, useSearchParams } from "next/navigation";

export default function MaterialsRedirectPage() {
  const router = useRouter();
  const params = useSearchParams();
  useEffect(() => {
    const project = params.get("project");
    router.replace(project ? `/artifacts/?project=${encodeURIComponent(project)}` : "/artifacts/");
  }, [router, params]);
  return null;
}
