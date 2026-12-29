import { api } from "./api";
import { useQuery } from "./useQuery";

export interface Environments {
  /** Environments that sent data in the last 30 days */
  environments: string[];
  /** The one every page is filtered to, empty for all */
  selected: string;
  /** Some rows carry no environment; they show only under all */
  unset: boolean;
}

const COOKIE = "visionary_environment";

export function useEnvironments() {
  return useQuery<Environments>("environments", (signal) => api<Environments>("/api/environments", { signal }));
}

/** The server reads the cookie on every request, so one reload moves the whole dashboard. */
export function switchEnvironment(name: string) {
  document.cookie = name ? `${COOKIE}=${encodeURIComponent(name)}; path=/; max-age=31536000; SameSite=Strict` : `${COOKIE}=; path=/; max-age=0; SameSite=Strict`;
  window.location.reload();
}

/** What an SDK accepts: lowercase letters, digits, dots, dashes and underscores. */
export const validEnvironment = (name: string) => /^[a-z0-9][a-z0-9._-]{0,62}$/.test(name);
