// HTTP API client (docs/api.md section 6 and A.1). GET only in M0.

export interface Features {
  readOnly: boolean;
  exec: boolean;
  secretReveal: boolean;
  portForward: boolean;
}

export interface Me {
  username: string;
  groups: string[];
  features: Features;
  /** Needed for non-GET requests from M2 on; never logged. */
  csrfToken: string;
}

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message);
  }
}

async function getJSON<T>(path: string): Promise<T> {
  let res: Response;
  try {
    res = await fetch(path, { headers: { Accept: "application/json" }, credentials: "same-origin" });
  } catch {
    throw new ApiError(0, "network", "server unreachable");
  }
  if (!res.ok) {
    let code = String(res.status);
    let message = res.statusText;
    try {
      const body = (await res.json()) as { error?: { code?: string; message?: string } };
      code = body.error?.code ?? code;
      message = body.error?.message ?? message;
    } catch {
      // non-JSON error body; keep the status text
    }
    throw new ApiError(res.status, code, message);
  }
  return (await res.json()) as T;
}

export const getMe = () => getJSON<Me>("/api/me");

export async function getNamespaces(): Promise<string[]> {
  const body = await getJSON<{ namespaces: string[] }>("/api/namespaces");
  return [...body.namespaces].sort();
}
