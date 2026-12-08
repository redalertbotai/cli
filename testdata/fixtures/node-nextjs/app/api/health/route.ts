import { formatStatus } from "@/lib/format";
import { checkHealth } from "@/services/healthService";

export async function GET(): Promise<Response> {
  return Response.json(checkHealth());
}

export async function HEAD(): Promise<Response> {
  return new Response(formatStatus("ready", "ok"), { status: 200 });
}
