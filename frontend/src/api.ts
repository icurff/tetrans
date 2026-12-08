export interface Transfer {
  id: number;
  status: string;
  filename: string;
  caption?: string;
  destination?: string;
  topicId?: number;
  topicTitle?: string;
  albumCount?: number;
  albumUploaded?: number;
  messageId?: number;
  downloadedBytes: number;
  uploadedBytes: number;
  totalBytes: number;
  downloadSpeed: number;
  uploadSpeed: number;
  error?: string;
  createdAt: string;
  updatedAt: string;
}
export interface Monitor {
  cpuPercent: number;
  ramUsed: number;
  ramTotal: number;
  diskUsed: number;
  diskTotal: number;
  networkRx: number;
  networkTx: number;
  monthlyRx: number;
  monthlyTx: number;
  activeWorkers: number;
}
export interface TelegramStatus {
  connected: boolean;
  displayName?: string;
  phone?: string;
}
export interface Chat {
  id: string | number;
  title: string;
  type: string;
  forum: boolean;
}
export interface Topic { id: number; title: string; closed: boolean }

export class ApiError extends Error {
  constructor(
    message: string,
    public status: number,
  ) {
    super(message);
  }
}
export async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch(`/api${path}`, {
    credentials: "same-origin",
    ...init,
    headers: {
      ...(init?.body ? { "Content-Type": "application/json" } : {}),
      ...init?.headers,
    },
  });
  if (!response.ok) {
    let message = `Yêu cầu thất bại (${response.status})`;
    try {
      const payload = await response.json();
      if (typeof payload.error === "string") message = payload.error;
    } catch {
      /* server returned no JSON error */
    }
    throw new ApiError(message, response.status);
  }
  if (response.status === 204) return undefined as T;
  const text = await response.text();
  return text ? (JSON.parse(text) as T) : (undefined as T);
}
export function post<T>(path: string, body?: unknown) {
  return request<T>(path, {
    method: "POST",
    body: body === undefined ? undefined : JSON.stringify(body),
  });
}
export function bytes(value: number | undefined) {
  if (value == null || !Number.isFinite(value) || value < 0) return "—";
  if (value === 0) return "0 B";
  const unit = Math.min(Math.floor(Math.log(value) / Math.log(1024)), 4);
  return `${(value / 1024 ** unit).toFixed(unit ? 1 : 0)} ${["B", "KB", "MB", "GB", "TB"][unit]}`;
}
export const date = (value?: string) =>
  value ? new Date(value).toLocaleString("vi-VN") : "—";
