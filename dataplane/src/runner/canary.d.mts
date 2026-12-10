export interface CanaryResult {
  ok: boolean;
  attempts: number;
  ms: number;
  reason?: string;
}
export function canaryTargets(env?: Record<string, string | undefined>, ipv6?: boolean): string[];
export function networkCanary(options?: { addr?: string; addrs?: string[]; host?: string; boundMs?: number; attemptMs?: number; dnsServers?: string[] }): Promise<CanaryResult>;
