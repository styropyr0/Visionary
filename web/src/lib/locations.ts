import { api, rangeQuery, type Result } from "./api";

export interface LocationStats {
  requests: number;
  errors_4xx: number;
  errors_5xx: number;
  avg_ms: number | null;
  p95_ms: number | null;
  error_rate: number;
}

export interface CountryStats extends LocationStats {
  code: string;
  name: string;
  ips: number;
  cities: number;
}

export interface CityStats extends LocationStats {
  city: string;
  country: string;
  country_name: string;
  lat: number;
  lon: number;
  ips: number;
}

export interface LocationTotals {
  requests: number;
  avg_ms: number | null;
  error_rate: number | null;
  p95_ms?: number | null;
}

export interface LocationsView {
  enabled: true;
  can_admin: boolean;
  /** The database's own type, such as GeoLite2-City */
  source: string;
  total: LocationTotals;
  previous: LocationTotals;
  located: number;
  /** Requests read by address, less than the total when cut */
  covered: number;
  cut: boolean;
  unknown: { none: number; private: number; unlisted: number };
  countries: CountryStats[];
  cities: CityStats[];
  services: string[];
}

export type LocationsResponse = LocationsView | { enabled: false; can_admin: boolean };

export interface CountryDetail {
  code: string;
  name: string;
  total: LocationStats;
  ips: number;
  ips_covered: number;
  statuses: Record<string, number>;
  series: Result;
  routes: Result;
  cities: CityStats[];
  networks: (LocationStats & { network: string; asn: number; ips: number })[];
  addresses: (LocationStats & { ip: string; city: string; network: string })[];
}

/** Where one address is, sent with a request or a trace */
export interface Origin {
  ip: string;
  kind: "public" | "private" | "none";
  /** Whether a location database is set */
  enabled: boolean;
  place?: string;
  country?: string;
  city?: string;
  network?: string;
  asn?: number;
}

export type Metric = "requests" | "avg_ms" | "p95_ms" | "error_rate";

export const locationsApi = {
  all: (from: Date, to: Date, filters: Record<string, string>, signal?: AbortSignal) => api<LocationsResponse>(`/api/locations?${rangeQuery(from, to, filters)}`, { signal }),
  country: (code: string, from: Date, to: Date, filters: Record<string, string>, signal?: AbortSignal) =>
    api<CountryDetail>(`/api/locations/${encodeURIComponent(code)}?${rangeQuery(from, to, filters)}`, { signal }),
  setDatabase: (value: string) => api("/api/settings/config", { method: "PUT", json: { geoip_city_db: value } }),
  /** Goes back to the GeoLite2 City file the server downloads by default */
  useDefaultDatabase: () => api("/api/settings/config", { method: "PUT", json: { geoip_city_db: null } }),
};

export function asResult<T extends object>(rows: T[], columns: (keyof T & string)[]): Result {
  return { columns, rows: rows.map((r) => columns.map((c) => r[c])), truncated: false, rows_read: 0, duration_ms: 0, sql: "", bucket: 0, from: "", to: "" };
}

export interface Scale {
  min: number;
  max: number;
  /** 0 to 1 along the gradient */
  at: (v: number) => number;
}

/** Counts and latencies get a log scale so one busy country doesn't hide the rest, rates stay linear from zero */
export function scaleOf(values: number[], metric: Metric): Scale {
  const vals = values.filter((v) => Number.isFinite(v) && (metric === "error_rate" || v > 0));
  if (metric === "error_rate") {
    const max = Math.max(1, ...vals);
    return { min: 0, max, at: (v) => Math.min(1, Math.max(0, v / max)) };
  }
  const min = vals.length ? Math.min(...vals) : 1;
  const max = vals.length ? Math.max(...vals) : 1;
  const span = Math.log(max / min);
  return { min, max, at: (v) => (span > 0 ? Math.min(1, Math.max(0, Math.log(Math.max(v, min) / min) / span)) : 1) };
}

const channels = (hex: string) => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16));

/** A colour along the theme's sequential ramp */
export function rampColor(ramp: string[], t: number): string {
  const x = Math.min(1, Math.max(0, t)) * (ramp.length - 1);
  const i = Math.min(ramp.length - 2, Math.floor(x));
  const a = channels(ramp[i]);
  const b = channels(ramp[i + 1]);
  return `rgb(${a.map((v, k) => Math.round(v + (b[k] - v) * (x - i))).join(",")})`;
}
