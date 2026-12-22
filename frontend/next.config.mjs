const backend = process.env.BACKEND_URL ?? "http://localhost:8080";
const allowedDevOrigins = ["127.0.0.1"];
for (const publicURL of [process.env.DEV_PUBLIC_URL, ...(process.env.DEV_PUBLIC_URLS || "").split(",")]) {
  if (publicURL?.trim()) allowedDevOrigins.push(new URL(publicURL.trim()).hostname);
}

/** @type {import('next').NextConfig} */
const config = {
  output: "standalone",
  experimental: { proxyClientMaxBodySize: 51 * 1024 * 1024 },
  outputFileTracingRoot: process.cwd(),
  devIndicators: false,
  // Mobile development binds Next.js to all interfaces. Keep dev-only asset
  // access limited to loopback and the single LAN address chosen at startup.
  allowedDevOrigins: [...new Set(allowedDevOrigins)],
  // File Browser's root resource endpoint is `/api/resources/`. Removing the
  // trailing slash makes it redirect outside its configured base URL.
  skipTrailingSlashRedirect: true,
  // The app shell contains content-hashed asset URLs and must be revalidated
  // after every deployment. Next otherwise marks this prerendered page as
  // cacheable for a year, which can leave ingress/public proxies serving an
  // old release even after the Frontend Pod has rolled successfully.
  async headers() {
    return ["/", "/skills/local-computer", "/connectors", "/connectors/:path*", "/workspace-initialize"].map((source) => ({
        source,
        headers: [
          {
            key: "Cache-Control",
            value: "no-cache, max-age=0, must-revalidate",
          },
        ],
      }));
  },
  async rewrites() {
    return [
      {
        source: "/api/v1/files/api/resources/",
        destination: `${backend}/api/v1/files/api/resources/`,
      },
      { source: "/api/:path*", destination: `${backend}/api/:path*` },
    ];
  },
};

export default config;
