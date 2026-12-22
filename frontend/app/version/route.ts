export const dynamic = "force-dynamic";
export const revalidate = 0;

const frontendVersion = process.env.NEXT_PUBLIC_TUGANTRY_FRONTEND_VERSION || "development";

export async function GET() {
  return Response.json(
    { version: frontendVersion },
    { headers: { "Cache-Control": "no-store, max-age=0" } },
  );
}
