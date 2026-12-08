import { api, rangeQuery, type Result } from "./api";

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
  queues: number;
  waiting: number;
  publish_rate: number;
  deliver_rate: number;
  /** total waiting over the range, oldest first */
  spark: (number | null)[];
}

export type QueueFlag = "no_consumers" | "growing" | "old" | "dead" | "lag";

export const FLAG_LABEL: Record<QueueFlag, string> = {
  no_consumers: "No consumers",
  growing: "Growing",
  old: "Old messages",
  dead: "Dead letters",
  lag: "Consumer lag",
};

export interface QueueRow {
  host: string;
  broker: string;
  kind: string;
  name: string;
  vhost: string;
  ready: number | null;
  unacked: number | null;
  delayed: number | null;
  retry: number | null;
  dead: number | null;
  lag: number | null;
  consumers: number | null;
  publish_rate: number | null;
  deliver_rate: number | null;
  ack_rate: number | null;
  oldest_age_s: number | null;
  at: string;
  /** ready, or a Kafka group's lag */
  waiting: number;
  spark: (number | null)[];
  growth_per_min: number | null;
  drain_s: number | null;
  flags: QueueFlag[];
}

export interface QueuesState {
  totals: { queues: number; waiting: number; in_progress: number; consumers: number; publish_rate: number; deliver_rate: number; attention: number };
  brokers: Broker[];
  queues: QueueRow[];
}

export interface QueueHistory {
  depth: Result;
  rates: Result;
  consumers: Result;
  oldest: Result;
  jobs: JobRow[];
}

export interface BrokerHistory {
  up: Result;
  connections: Result;
  memory: Result;
}

export interface JobErrorGroup {
  type: string;
  message: string;
  count: number;
  last_at: string;
  last_request_id: string;
}

export interface JobRuns {
  outcomes: Result;
  durations: Result;
  errors: JobErrorGroup[];
  /** created_at, status, attempt, duration_ms, wait_ms, queue, instance, error, request_id, trace_id, parent_request_id */
  runs: Result;
}

export const BROKER_KINDS: Record<string, string> = { rabbitmq: "RabbitMQ", redis: "Redis", kafka: "Kafka" };

export const jobsApi = {
  summary: (from: Date, to: Date, filters: { service?: string; queue?: string }, signal?: AbortSignal) =>
    api<JobsSummary>(`/api/jobs?${rangeQuery(from, to, { service: filters.service ?? "", queue: filters.queue ?? "" })}`, { signal }),
  runs: (name: string, service: string, from: Date, to: Date, signal?: AbortSignal) =>
    api<JobRuns>(`/api/jobs/runs?${rangeQuery(from, to, { name, service })}`, { signal }),
  queues: (from: Date, to: Date, signal?: AbortSignal) => api<QueuesState>(`/api/queues?${rangeQuery(from, to)}`, { signal }),
  queueHistory: (q: QueueRow, from: Date, to: Date, signal?: AbortSignal) =>
    api<QueueHistory>(`/api/queues/history?${rangeQuery(from, to, { host: q.host, broker: q.broker, queue: q.name })}`, { signal }),
  brokerHistory: (b: Broker, from: Date, to: Date, signal?: AbortSignal) =>
    api<BrokerHistory>(`/api/queues/broker?${rangeQuery(from, to, { host: b.host, broker: b.name })}`, { signal }),
};
