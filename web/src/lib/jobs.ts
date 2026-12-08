import { api, rangeQuery } from "./api";

export type JobStatus = "ok" | "failed" | "retrying" | "dead" | "timeout";

export interface JobRow {
  name: string;
  service: string;
  queue: string;
  runs: number;
  failed: number;
  retrying: number;
  dead: number;
  failure_rate: number | null;
  p50_ms: number | null;
  p95_ms: number | null;
  wait_p95_ms: number | null;
  last_at: string;
  last_status: JobStatus | string;
  last_ok_at: string;
}

export interface JobsSummary {
  totals: { runs: number; failed: number; dead: number; failure_rate: number | null; p95_ms: number | null; wait_p95_ms: number | null };
  jobs: JobRow[];
  services: string[];
  truncated: boolean;
}

export interface Broker {
  host: string;
  name: string;
  /** rabbitmq, redis or kafka */
  kind: string;
  version: string;
  notes: string[];
  up: boolean;
  alarms: string[];
  connections: number | null;
  channels: number | null;
  memory_bytes: number | null;
  sampled_at: string;
  last_seen: string;
  /** no report for 10 minutes */
  stale: boolean;
}

export interface QueuesState {
  brokers: Broker[];
  queue_columns: string[];
  queues: unknown[][];
}

export const BROKER_KINDS: Record<string, string> = { rabbitmq: "RabbitMQ", redis: "Redis", kafka: "Kafka" };

export const jobsApi = {
  summary: (from: Date, to: Date, filters: { service?: string; queue?: string }, signal?: AbortSignal) =>
    api<JobsSummary>(`/api/jobs?${rangeQuery(from, to, { service: filters.service ?? "", queue: filters.queue ?? "" })}`, { signal }),
  queues: (signal?: AbortSignal) => api<QueuesState>("/api/queues", { signal }),
};
