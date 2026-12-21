import { fileURLToPath } from "node:url";

const isExport = process.env.NEXT_EXPORT === "1";

/** @type {import('next').NextConfig} */
const nextConfig = {
  // Inline the disabled default even when the build environment omits this flag.
  env: { NEXT_PUBLIC_AEGISS_M4_UI: process.env.NEXT_PUBLIC_AEGISS_M4_UI ?? "0" },
  turbopack: { root: fileURLToPath(new URL(".", import.meta.url)) },
  reactCompiler: true,
  compiler: { removeConsole: process.env.NODE_ENV === "production" },
  ...(isExport
    ? { output: "export", images: { unoptimized: true }, trailingSlash: true }
    : {
        async redirects() {
          return [{ source: "/workbench", destination: "/tasks", permanent: false }];
        },
        async rewrites() {
          const backend = process.env.AEGISS_API ?? "http://127.0.0.1:8585";
          return [{ source: "/api/:path*", destination: `${backend}/api/:path*` }];
        },
      }),
};

export default nextConfig;
