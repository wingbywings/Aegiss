import { fileURLToPath } from "node:url";

const isExport = process.env.NEXT_EXPORT === "1";

/** @type {import('next').NextConfig} */
const nextConfig = {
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
