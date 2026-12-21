export class ApiError extends Error {
  status: number;

  constructor(message: string, status = 0) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

let unauthorizedHandler: (() => void) | null = null;

/** Called once per 401 so the shell can re-check the session and fall back to login. */
export function setUnauthorizedHandler(handler: (() => void) | null) {
  unauthorizedHandler = handler;
}

export async function request<T>(path: string, init?: RequestInit): Promise<T> {
  let response: Response;
  try {
    response = await fetch(path, {
      credentials: "include",
      ...init,
      headers: {
        ...(init?.body ? { "Content-Type": "application/json" } : {}),
        ...init?.headers,
      },
    });
  } catch (cause) {
    // 主动取消不是网络故障；调用方按 AbortError 静默忽略即可。
    if (init?.signal?.aborted) throw cause;
    throw new ApiError("无法连接服务端，确认后端已启动");
  }
  let payload: { success?: boolean; message?: string; data?: T } | null = null;
  try {
    payload = await response.json();
  } catch (cause) {
    if (init?.signal?.aborted) throw cause;
    payload = null;
  }
  // A wrong password also answers 401, but it must stay on the login form.
  if (response.status === 401 && path !== "/api/login") {
    unauthorizedHandler?.();
  }
  if (!response.ok || payload?.success === false) {
    throw new ApiError(
      payload?.message ?? `请求失败 (${response.status})`,
      response.status,
    );
  }
  if (payload && typeof payload === "object" && "data" in payload) {
    return payload.data as T;
  }
  return payload as T;
}

export function post<T>(
  path: string,
  body: unknown,
  options?: Pick<RequestInit, "signal">,
): Promise<T> {
  return request<T>(path, {
    ...options,
    method: "POST",
    body: JSON.stringify(body),
  });
}
