// Fetch wrapper for the Go API. Failed requests throw ApiError; a 401 sends
// the browser to /login?next=<current path>.

export type ValidationErrors = Record<string, string[]>;

export class ApiError extends Error {
  readonly status: number;
  readonly errors: ValidationErrors;

  constructor(status: number, message: string, errors: ValidationErrors = {}) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.errors = errors;
  }

  /** The first message for a field (JSON path, e.g. "author.name"). */
  field(name: string): string | undefined {
    return this.errors[name]?.[0];
  }
}

export type RequestOptions = {
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  /** Sent as JSON, or as is when FormData (multipart). */
  body?: unknown;
  signal?: AbortSignal;
  /** Set to false to handle 401 yourself instead of redirecting to /login. */
  redirectOn401?: boolean;
};

export async function api<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  let body: BodyInit | undefined;
  if (options.body instanceof FormData) {
    body = options.body;
  } else if (options.body !== undefined) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(options.body);
  }

  const res = await fetch(`/api${path}`, {
    method: options.method ?? (body === undefined ? "GET" : "POST"),
    headers,
    body,
    signal: options.signal,
    credentials: "same-origin",
  });

  if (res.status === 401 && options.redirectOn401 !== false && location.pathname !== "/login") {
    const next = location.pathname + location.search;
    location.assign(`/login?next=${encodeURIComponent(next)}`);
  }
  if (!res.ok) {
    const data = (await res.json().catch(() => ({}))) as {
      message?: string;
      errors?: ValidationErrors;
    };
    throw new ApiError(res.status, data.message ?? res.statusText, data.errors);
  }
  if (res.status === 204) {
    return undefined as T;
  }
  return (await res.json()) as T;
}
