import { fileURLToPath } from "node:url";

// Static export: `NEXT_EXPORT=1 next build` produces a pure static directory at out/
// (copied to ../web/dist by scripts/copy-dist.mjs for go:embed). Dev (next dev) keeps the
// /api reverse proxy and hot reload.
const isExport = process.env.NEXT_EXPORT === "1";

/** @returns {import('next').NextConfig} */
function routingConfig() {
  if (isExport) {
    return { output: "export", images: { unoptimized: true }, trailingSlash: true };
  }
  return {
    async rewrites() {
      const backend = process.env.SAFEGUARD_NEXT_API ?? "http://localhost:18787";
      return [{ source: "/api/:path*", destination: `${backend}/api/:path*` }];
    },
  };
}

/** @type {import('next').NextConfig} */
const nextConfig = {
  turbopack: { root: fileURLToPath(new URL(".", import.meta.url)) },
  reactCompiler: true,
  // Never gzip SSE streams (production static export is served by Go, which handles compression itself).
  compress: false,
  allowedDevOrigins: ["*.*.*.*"],
  compiler: {
    removeConsole: process.env.NODE_ENV === "production",
  },
  ...routingConfig(),
};

export default nextConfig;
