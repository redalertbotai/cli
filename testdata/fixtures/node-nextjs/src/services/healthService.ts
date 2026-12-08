import { formatStatus } from "@/lib/format";
import { loadStatus } from "@/repositories/healthRepo";

export function checkHealth(): { status: string } {
  return { status: formatStatus("health", loadStatus()) };
}
