import { lazy, Suspense, useEffect, useMemo, useState } from "react";
import type { FormEvent, ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getCoreRowModel, useReactTable } from "@tanstack/react-table";
import type { ColumnDef } from "@tanstack/react-table";
import { zodResolver } from "@hookform/resolvers/zod";
import { useForm } from "react-hook-form";
import { z } from "zod";
import { create } from "zustand";
import {
  NavLink,
  Navigate,
  Route,
  Routes,
  useLocation,
  useNavigate,
} from "react-router-dom";
import {
  Activity,
  ArrowDown,
  ArrowUp,
  CheckCircle2,
  CircleAlert,
  Clock3,
  CloudUpload,
  FileVideo2,
  HardDrive,
  LayoutDashboard,
  List,
  LogOut,
  Menu,
  Moon,
  Plus,
  RefreshCw,
  Search,
  Send,
  Server,
  Sun,
  Trash2,
  X,
} from "lucide-react";
import { ApiError, bytes, date, post, request } from "./api";
import type { Chat, Monitor, TelegramStatus, Topic, Transfer } from "./api";

type Status = TelegramStatus & {
  authStep?: "phone" | "code" | "password" | "connected";
};
type Snapshot = {
  transfers?: Transfer[];
  monitor?: Monitor;
  telegram?: Status;
};
const transferColumns: ColumnDef<Transfer>[] = [
  { accessorKey: "filename", header: "Tệp" },
  { accessorKey: "status", header: "Trạng thái" },
  { accessorKey: "uploadedBytes", header: "Tiến độ" },
  { accessorKey: "destination", header: "Đích gửi" },
  { accessorKey: "createdAt", header: "Ngày tạo" },
];
const active = [
  "QUEUED",
  "PREPARING",
  "TRANSFERRING",
  "FINALIZING",
  "RETRYING",
];
const labels: Record<string, string> = {
  QUEUED: "Đang chờ",
  PREPARING: "Đang chuẩn bị",
  TRANSFERRING: "Đang truyền",
  FINALIZING: "Đang hoàn tất",
  COMPLETED: "Hoàn tất",
  FAILED: "Thất bại",
  CANCELLED: "Đã hủy",
  RETRYING: "Đang thử lại",
  PAUSED: "Tạm dừng",
  NEEDS_REVIEW: "Cần kiểm tra",
};
const formatSpeed = (n?: number) => (n == null ? "—" : `${bytes(n)}/s`);
const formatDuration = (seconds: number) => {
  const total = Math.round(seconds);
  const hours = Math.floor(total / 3600);
  const minutes = Math.floor(total / 60) % 60;
  const remainder = total % 60;
  return hours ? `${hours}:${String(minutes).padStart(2, "0")}:${String(remainder).padStart(2, "0")}` : `${minutes}:${String(remainder).padStart(2, "0")}`;
};
const NetworkChart = lazy(() => import("./NetworkChart"));
const useTheme = create<{ dark: boolean; toggle: () => void }>((set) => ({
  dark: localStorage.getItem("teletransfer-theme") === "dark",
  toggle: () => set((state) => ({ dark: !state.dark })),
}));
const eta = (item: Transfer) =>
  item.totalBytes > 0 &&
  item.uploadSpeed > 0 &&
  item.uploadedBytes < item.totalBytes
    ? `${Math.ceil((item.totalBytes - item.uploadedBytes) / item.uploadSpeed / 60)} phút`
    : "—";
const errorText = (e: unknown) =>
  e instanceof Error ? e.message : "Có lỗi xảy ra";

function Notice({
  children,
  retry,
}: {
  children: ReactNode;
  retry?: () => void;
}) {
  return (
    <div className="notice" role="alert">
      <CircleAlert size={18} />
      <span>{children}</span>
      {retry && (
        <button className="link" onClick={retry}>
          Thử lại
        </button>
      )}
    </div>
  );
}
function Loading() {
  return <div className="empty">Đang tải dữ liệu…</div>;
}
function StatusBadge({ status }: { status: string }) {
  return (
    <span className={`badge ${status.toLowerCase()}`}>
      <span />
      {labels[status] ?? status}
    </span>
  );
}
function useLiveUpdates(enabled: boolean) {
  const client = useQueryClient();
  useEffect(() => {
    if (!enabled) return;
    const events = new EventSource("/api/events");
    const refresh = () => {
      void client.invalidateQueries({ queryKey: ["transfers"] });
      void client.invalidateQueries({ queryKey: ["monitor"] });
      void client.invalidateQueries({ queryKey: ["telegram"] });
    };
    const update = (event: MessageEvent) => {
      try {
        const data = JSON.parse(event.data) as Snapshot;
        if (data.transfers) client.setQueryData(["transfers"], data.transfers);
        if (data.monitor) client.setQueryData(["monitor"], data.monitor);
        if (data.telegram) client.setQueryData(["telegram"], data.telegram);
      } catch {
        refresh();
      }
    };
    events.addEventListener("update", update as EventListener);
    events.onopen = refresh;
    return () => events.close();
  }, [client, enabled]);
}
function Login({ onLogin }: { onLogin: () => void }) {
  const { register, handleSubmit, formState: { errors } } = useForm<{ password: string }>({
    resolver: zodResolver(z.object({ password: z.string().min(1, "Vui lòng nhập mật khẩu") })),
  });
  const login = useMutation({
    mutationFn: (password: string) => post("/auth/login", { password }),
    onSuccess: onLogin,
  });
  return (
    <main className="login-page">
      <form className="login-box" onSubmit={handleSubmit(({ password }) => login.mutate(password))}>
        <div className="brand-mark">
          <Send size={20} />
        </div>
        <h1>Chào mừng trở lại</h1>
        <p>Đăng nhập để quản lý các lượt truyền của bạn.</p>
        <label>
          Mật khẩu
          <input
            type="password"
            autoComplete="current-password"
            {...register("password")}
          />
        </label>
        {errors.password && <Notice>{errors.password.message}</Notice>}
        {login.error && <Notice>{errorText(login.error)}</Notice>}
        <button className="primary wide" disabled={login.isPending}>
          {login.isPending ? "Đang đăng nhập…" : "Đăng nhập"}
        </button>
      </form>
    </main>
  );
}
function Shell({ onLogout }: { onLogout: () => void }) {
  const [menu, setMenu] = useState(false);
  const dark = useTheme((state) => state.dark);
  const toggleTheme = useTheme((state) => state.toggle);
  const navigate = useNavigate();
  const telegram = useQuery({
    queryKey: ["telegram"],
    queryFn: () => request<Status>("/telegram/status"),
  });
  useEffect(() => {
    document.documentElement.dataset.theme = dark ? "dark" : "light";
    localStorage.setItem("teletransfer-theme", dark ? "dark" : "light");
  }, [dark]);
  const logout = useMutation({
    mutationFn: () => post("/auth/logout"),
    onSuccess: onLogout,
  });
  return (
    <div className="layout min-h-screen">
      <aside className={`sidebar ${menu ? "open" : ""}`}>
        <div className="logo">
          <div className="brand-mark">
            <Send size={18} />
          </div>
          <div>
            <strong>TeleTransfer</strong>
            <small>Transfer manager</small>
          </div>
          <button
            className="icon mobile-close"
            aria-label="Đóng menu"
            onClick={() => setMenu(false)}
          >
            <X size={18} />
          </button>
        </div>
        <div className="nav-label">Không gian làm việc</div>
        <nav onClick={() => setMenu(false)}>
          <NavLink to="/" end>
            <LayoutDashboard size={18} /> Tổng quan
          </NavLink>
          <NavLink to="/transfers">
            <List size={18} /> Truyền tải
          </NavLink>
          <NavLink to="/history">
            <Clock3 size={18} /> Lịch sử
          </NavLink>
          <NavLink to="/telegram">
            <Send size={18} /> Telegram
          </NavLink>
        </nav>
        <div className="side-bottom">
          <div className="connection">
            <span className={telegram.data?.connected ? "dot online" : "dot"} />
            <div>
              <strong>
                {telegram.isLoading
                  ? "Đang kiểm tra Telegram"
                  : telegram.isError
                    ? "Không thể tải trạng thái"
                    : telegram.data?.connected
                      ? "Telegram đã kết nối"
                      : "Telegram chưa kết nối"}
              </strong>
              <small>{telegram.data?.displayName || "Quản lý tài khoản"}</small>
            </div>
          </div>
          <button className="side-action" onClick={toggleTheme}>
            {dark ? <Sun size={17} /> : <Moon size={17} />}
            {dark ? "Giao diện sáng" : "Giao diện tối"}
          </button>
          <button
            className="side-action"
            onClick={() => logout.mutate()}
            disabled={logout.isPending}
          >
            <LogOut size={17} />
            Đăng xuất
          </button>
          {logout.error && <Notice>{errorText(logout.error)}</Notice>}
        </div>
      </aside>
      <div className="workspace">
        <header className="topbar">
          <button
            className="icon mobile-menu"
            aria-label="Mở menu"
            onClick={() => setMenu(true)}
          >
            <Menu size={20} />
          </button>
          <span className="top-context">Không gian cá nhân</span>
          <div className="top-actions">
            <button
              className="primary"
              onClick={() => navigate("/transfers?new=1")}
            >
              <Plus size={17} /> Tạo tác vụ
            </button>
          </div>
        </header>
        <main className="content">
          <Routes>
            <Route path="/" element={<Dashboard />} />
            <Route path="/transfers" element={<Transfers />} />
            <Route path="/history" element={<Transfers history />} />
            <Route path="/telegram" element={<Telegram />} />
            <Route path="*" element={<Navigate to="/" replace />} />
          </Routes>
        </main>
      </div>
    </div>
  );
}
function useTransfers() {
  return useQuery({
    queryKey: ["transfers"],
    queryFn: () => request<Transfer[]>("/transfers"),
  });
}
function Heading({
  title,
  description,
  action,
}: {
  title: string;
  description: string;
  action?: ReactNode;
}) {
  return (
    <div className="heading">
      <div>
        <h1>{title}</h1>
        <p>{description}</p>
      </div>
      {action}
    </div>
  );
}
function Metric({
  icon,
  title,
  value,
  hint,
}: {
  icon: ReactNode;
  title: string;
  value: ReactNode;
  hint?: string;
}) {
  return (
    <div className="metric">
      <div className="metric-top">
        <span>{title}</span>
        <span className="metric-icon">{icon}</span>
      </div>
      <strong>{value}</strong>
      {hint && <small>{hint}</small>}
    </div>
  );
}
function Meter({
  title,
  used,
  total,
  percent,
}: {
  title: string;
  used?: number;
  total?: number;
  percent?: number;
}) {
  const progress =
    percent ?? (total && used != null ? (used / total) * 100 : undefined);
  return (
    <div className="meter">
      <div>
        <span>{title}</span>
        <strong>
          {progress == null ? "—" : `${Math.min(100, progress).toFixed(0)}%`}
        </strong>
      </div>
      <div className="track">
        <span
          style={{ width: `${Math.max(0, Math.min(100, progress ?? 0))}%` }}
        />
      </div>
      {total != null && (
        <small>
          {bytes(used)} / {bytes(total)}
        </small>
      )}
    </div>
  );
}
function Dashboard() {
  const transfers = useTransfers();
  const monitor = useQuery({
    queryKey: ["monitor"],
    queryFn: () => request<Monitor>("/monitor"),
  });
  const [samples, setSamples] = useState<{ rx: number; tx: number }[]>([]);
  useEffect(() => {
    if (monitor.data)
      setSamples((previous) =>
        [
          ...previous,
          { rx: monitor.data.networkRx, tx: monitor.data.networkTx },
        ].slice(-40),
      );
  }, [monitor.data]);
  const rows = transfers.data ?? [];
  const counts = {
    active: rows.filter(
      (t) => active.includes(t.status) && t.status !== "QUEUED",
    ).length,
    queued: rows.filter((t) => t.status === "QUEUED").length,
    complete: rows.filter((t) => t.status === "COMPLETED").length,
    failed: rows.filter((t) => t.status === "FAILED").length,
  };
  return (
    <>
      <Heading
        title="Tổng quan"
        description="Theo dõi hoạt động truyền tải và tài nguyên máy chủ."
      />
      <div className="summary-grid">
        <Metric
          title="Đang hoạt động"
          value={transfers.data ? counts.active : "—"}
          icon={<Activity size={18} />}
          hint="Tác vụ đang xử lý"
        />
        <Metric
          title="Đang chờ"
          value={transfers.data ? counts.queued : "—"}
          icon={<Clock3 size={18} />}
          hint="Trong hàng đợi"
        />
        <Metric
          title="Hoàn tất"
          value={transfers.data ? counts.complete : "—"}
          icon={<CheckCircle2 size={18} />}
          hint="Tác vụ đã gửi"
        />
        <Metric
          title="Thất bại"
          value={transfers.data ? counts.failed : "—"}
          icon={<CircleAlert size={18} />}
          hint="Cần kiểm tra"
        />
      </div>
      {transfers.error && (
        <Notice retry={() => void transfers.refetch()}>
          {errorText(transfers.error)}
        </Notice>
      )}
      <div className="dashboard-grid">
        <section className="panel activity-panel">
          <div className="panel-heading">
            <div>
              <h2>Hoạt động mạng</h2>
              <p>Tốc độ truyền dữ liệu hiện tại</p>
            </div>
            <span className="live">
              <span className="dot online" /> Trực tiếp
            </span>
          </div>
          {monitor.isLoading ? (
            <Loading />
          ) : monitor.error ? (
            <Notice retry={() => void monitor.refetch()}>
              {errorText(monitor.error)}
            </Notice>
          ) : (
            <>
              <div className="speed-grid">
                <div>
                  <span>
                    <ArrowDown size={15} /> Tải xuống
                  </span>
                  <strong>{formatSpeed(monitor.data?.networkRx)}</strong>
                </div>
                <div>
                  <span>
                    <ArrowUp size={15} /> Tải lên
                  </span>
                  <strong>{formatSpeed(monitor.data?.networkTx)}</strong>
                </div>
              </div>
              <div
                className="activity-visual"
                role="img"
                aria-label={`Biểu đồ ${samples.length} mẫu tốc độ mạng gần đây`}
              >
                <Suspense fallback={<span>Đang tải biểu đồ…</span>}>
                  <NetworkChart samples={samples} />
                </Suspense>
              </div>
              <div className="activity-footer">
                <span>Workers đang chạy</span>
                <strong>{monitor.data?.activeWorkers ?? "—"}</strong>
              </div>
            </>
          )}
        </section>
        <section className="panel resources">
          <div className="panel-heading">
            <div>
              <h2>Tài nguyên máy chủ</h2>
              <p>Mức sử dụng hiện tại</p>
            </div>
            <Server size={18} />
          </div>
          {monitor.isLoading ? (
            <Loading />
          ) : monitor.error ? (
            <Notice retry={() => void monitor.refetch()}>
              {errorText(monitor.error)}
            </Notice>
          ) : (
            <>
              <Meter title="CPU" percent={monitor.data?.cpuPercent} />
              <Meter
                title="Bộ nhớ"
                used={monitor.data?.ramUsed}
                total={monitor.data?.ramTotal}
              />
              <Meter
                title="Ổ đĩa"
                used={monitor.data?.diskUsed}
                total={monitor.data?.diskTotal}
              />
            </>
          )}
        </section>
      </div>
      <section className="panel latest">
        <div className="panel-heading">
          <div>
            <h2>Truyền tải gần đây</h2>
            <p>Theo dõi các tác vụ mới nhất</p>
          </div>
          <NavLink className="text-link" to="/transfers">
            Xem tất cả
          </NavLink>
        </div>
        {transfers.isLoading ? (
          <Loading />
        ) : (
          <TransferTable rows={rows.slice(0, 5)} compact />
        )}
      </section>
      <section className="bandwidth">
        <HardDrive size={19} />
        <div>
          <strong>Lưu lượng tháng này khi dịch vụ chạy</strong>
          <span>
            Nhận {bytes(monitor.data?.monthlyRx)} · Gửi{" "}
            {bytes(monitor.data?.monthlyTx)}
          </span>
        </div>
      </section>
    </>
  );
}
function TransferTable({
  rows,
  compact = false,
}: {
  rows: Transfer[];
  compact?: boolean;
}) {
  const client = useQueryClient();
  const [editingId, setEditingId] = useState<number | null>(null);
  const action = useMutation({
    mutationFn: ({
      id,
      name,
    }: {
      id: number;
      name: "cancel" | "retry" | "delete";
    }) =>
      name === "delete"
        ? request(`/transfers/${id}`, { method: "DELETE" })
        : post(`/transfers/${id}/${name}`),
    onSuccess: () => void client.invalidateQueries({ queryKey: ["transfers"] }),
  });
  const table = useReactTable({ data: rows, columns: transferColumns, getCoreRowModel: getCoreRowModel() });
  if (!rows.length)
    return (
      <div className="empty">
        <div className="empty-icon">
          <FileVideo2 size={22} />
        </div>
        <strong>Chưa có tác vụ nào</strong>
        <span>Các lượt truyền tải sẽ xuất hiện ở đây.</span>
      </div>
    );
  return (
    <>
      {action.error && <Notice>{errorText(action.error)}</Notice>}
      <div className="table-wrap">
        <table>
          <thead>
            <tr>
              <th>Tệp</th>
              <th>Trạng thái</th>
              <th>Tiến độ</th>
              <th>Đích gửi</th>
              <th>Ngày tạo</th>
              {!compact && <th>Thao tác</th>}
            </tr>
          </thead>
          <tbody>
            {table.getRowModel().rows.map((row) => {
              const item = row.original;
              return <tr key={item.id}>
                <td>
                  <div className="file-cell">
                    <div className="file-icon">
                      <FileVideo2 size={19} />
                    </div>
                    <div>
                      <strong>{item.filename || `Tác vụ #${item.id}`}</strong>
                      <small>
                        {item.error || item.caption || `#${item.id}`}
                      </small>
                    </div>
                  </div>
                </td>
                <td>
                  <StatusBadge status={item.status} />
                </td>
                <td>
                  <div className="progress-cell">
                    <div className="track">
                      <span
                        style={{
                          width: `${item.totalBytes > 0 ? Math.min(100, (item.uploadedBytes / item.totalBytes) * 100) : item.status === "COMPLETED" ? 100 : 0}%`,
                        }}
                      />
                    </div>
                    <small>
                      {item.albumCount && item.albumCount > 1 ? `Đã chuẩn bị ${item.status === "COMPLETED" ? item.albumCount : item.albumUploaded ?? 0}/${item.albumCount} mục · ` : ""}
                      Gửi {bytes(item.uploadedBytes)}
                      {item.totalBytes > 0
                        ? ` / ${bytes(item.totalBytes)}`
                        : ""}
                    </small>
                    <small>
                      Nhận {bytes(item.downloadedBytes)} ·{" "}
                      {formatSpeed(item.downloadSpeed)}
                    </small>
                    <small>
                      Gửi {formatSpeed(item.uploadSpeed)} · Còn {eta(item)}
                    </small>
                  </div>
                </td>
                <td className="muted">
                  {item.destination === "self"
                    ? "Saved Messages"
                    : item.destination || "—"}
                  {item.topicTitle && <small>Topic: {item.topicTitle}</small>}
                </td>
                <td className="muted">{date(item.createdAt)}</td>
                {!compact && (
                  <td>
                    <div className="row-actions">
                      {[
                        "QUEUED",
                        "PREPARING",
                        "TRANSFERRING",
                        "RETRYING",
                      ].includes(item.status) && (
                        <button
                          onClick={() =>
                            action.mutate({ id: item.id, name: "cancel" })
                          }
                          disabled={action.isPending}
                        >
                          Hủy
                        </button>
                      )}
                      {["FAILED", "CANCELLED"].includes(item.status) && (
                        <button
                          onClick={() =>
                            action.mutate({ id: item.id, name: "retry" })
                          }
                          disabled={action.isPending}
                        >
                          Thử lại
                        </button>
                      )}
                      {item.status === "FAILED" && (
                        <button onClick={() => setEditingId(item.id)} disabled={action.isPending}>Sửa và thử lại</button>
                      )}
                      {[
                        "COMPLETED",
                        "FAILED",
                        "CANCELLED",
                        "NEEDS_REVIEW",
                      ].includes(item.status) && (
                        <button
                          aria-label={`Xóa tác vụ ${item.id}`}
                          onClick={() => {
                            if (window.confirm("Xóa tác vụ này khỏi lịch sử?"))
                              action.mutate({ id: item.id, name: "delete" });
                          }}
                          disabled={action.isPending}
                        >
                          <Trash2 size={16} />
                        </button>
                      )}
                    </div>
                  </td>
                )}
              </tr>;
            })}
          </tbody>
        </table>
      </div>
      {editingId !== null && <EditTransfer id={editingId} close={() => setEditingId(null)} />}
    </>
  );
}
function Transfers({ history = false }: { history?: boolean }) {
  const query = useTransfers();
  const location = useLocation();
  const navigate = useNavigate();
  const [search, setSearch] = useState("");
  const [filter, setFilter] = useState("all");
  const [sort, setSort] = useState("newest");
  const [showForm, setShowForm] = useState(
    () => new URLSearchParams(location.search).get("new") === "1",
  );
  useEffect(() => {
    if (new URLSearchParams(location.search).get("new") === "1")
      setShowForm(true);
  }, [location.search]);
  const rows = useMemo(
    () =>
      (query.data ?? [])
        .filter(
          (item) =>
            (!history || !active.includes(item.status)) &&
            (filter === "all" || item.status === filter) &&
            `${item.filename} ${item.id} ${item.error ?? ""}`
              .toLowerCase()
              .includes(search.toLowerCase()),
        )
        .sort((a, b) =>
          sort === "oldest"
            ? a.id - b.id
            : sort === "name"
              ? (a.filename || "").localeCompare(b.filename || "")
              : b.id - a.id,
        ),
    [query.data, search, filter, history, sort],
  );
  return (
    <>
      <Heading
        title={history ? "Lịch sử" : "Truyền tải"}
        description={
          history
            ? "Xem lại các tác vụ đã kết thúc."
            : "Tạo và quản lý các lượt truyền tới Telegram."
        }
        action={
          !history && (
            <button className="primary" onClick={() => setShowForm(true)}>
              <Plus size={17} /> Tạo tác vụ
            </button>
          )
        }
      />
      <section className="panel">
        <div className="toolbar">
          <div>
            <h2>{history ? "Lịch sử tác vụ" : "Tất cả tác vụ"}</h2>
            <p>
              {query.data ? `${rows.length} tác vụ` : "Danh sách truyền tải"}
            </p>
          </div>
          <div className="filters">
            <div className="search">
              <Search size={17} />
              <input
                aria-label="Tìm tác vụ"
                placeholder="Tìm tác vụ"
                value={search}
                onChange={(e) => setSearch(e.target.value)}
              />
            </div>
            <select
              aria-label="Lọc trạng thái"
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
            >
              <option value="all">Mọi trạng thái</option>
              {Object.entries(labels).map(([value, label]) => (
                <option key={value} value={value}>
                  {label}
                </option>
              ))}
            </select>
            <select
              aria-label="Sắp xếp"
              value={sort}
              onChange={(e) => setSort(e.target.value)}
            >
              <option value="newest">Mới nhất</option>
              <option value="oldest">Cũ nhất</option>
              <option value="name">Tên tệp</option>
            </select>
            <button
              className="icon border"
              aria-label="Làm mới"
              onClick={() => void query.refetch()}
            >
              <RefreshCw size={16} />
            </button>
          </div>
        </div>
        {query.isLoading ? (
          <Loading />
        ) : query.error ? (
          <Notice retry={() => void query.refetch()}>
            {errorText(query.error)}
          </Notice>
        ) : (
          <TransferTable rows={rows} />
        )}
      </section>
      {showForm && (
        <NewTransfer
          close={() => {
            setShowForm(false);
            if (location.search) navigate("/transfers", { replace: true });
          }}
        />
      )}
    </>
  );
}
type EditableTransfer = {
  id: number; urls: string[]; referer: string; userAgent: string; hasCookie: boolean;
  filename: string; caption: string; destination: string; topicId: number; rotation: number;
  mediaType: string; quality: string; sourceType: string;
};

function EditTransfer({ id, close }: { id: number; close: () => void }) {
  const query = useQuery({ queryKey: ["edit-transfer", id], queryFn: () => request<EditableTransfer>(`/transfers/${id}/edit`), retry: false, gcTime: 0 });
  if (query.data) return <NewTransfer close={close} edit={query.data} />;
  return <div className="overlay"><div className="dialog" role="dialog" aria-modal="true" aria-label="Sửa tác vụ">
    {query.isLoading ? <Loading /> : <Notice retry={() => void query.refetch()}>{errorText(query.error)}</Notice>}
    <div className="dialog-actions"><button type="button" className="secondary" onClick={close}>Đóng</button></div>
  </div></div>;
}

function NewTransfer({ close, edit }: { close: () => void; edit?: EditableTransfer }) {
  const client = useQueryClient();
  const parseURLs = (value: string) => value.split(/\s+/).filter(Boolean);
  const transferSchema = z.object({
    url: z.string().refine((value) => {
      const urls = parseURLs(value);
      return urls.length > 0 && urls.length <= (edit ? 10 : 100) && urls.every((raw) => {
        try { return ["http:", "https:"].includes(new URL(raw).protocol); } catch { return false; }
      });
    }, edit ? "Nhập từ 1 đến 10 URL HTTP hoặc HTTPS hợp lệ" : "Nhập từ 1 đến 100 URL HTTP hoặc HTTPS hợp lệ"),
    filename: z.string().max(255, "Tên tệp quá dài"),
    caption: z.string().max(1024, "Chú thích quá dài"),
    referer: z.string(), userAgent: z.string(), cookie: z.string().max(8192),
    destination: z.string().min(1, "Vui lòng chọn đích gửi"),
    mediaType: z.string(), quality: z.string(), topicId: z.string(), rotation: z.string(),
  });
  type TransferForm = z.infer<typeof transferSchema>;
  const { watch, setValue, getValues, handleSubmit, formState: { errors } } = useForm<TransferForm>({
    resolver: zodResolver(transferSchema),
    defaultValues: { url: edit?.urls.join("\n") ?? "", filename: edit?.filename ?? "", caption: edit?.caption ?? "", referer: edit?.referer ?? "", userAgent: edit?.userAgent ?? "", cookie: "", destination: edit?.destination ?? "", mediaType: edit?.mediaType ?? "document", quality: edit?.quality ?? "", topicId: edit?.topicId ? String(edit.topicId) : "", rotation: String(edit?.rotation ?? 0) },
  });
  const form = watch();
  const urls = parseURLs(form.url);
  const [advanced, setAdvanced] = useState(!!edit);
  const [clearCookie, setClearCookie] = useState(false);
  const [mediaTypeChosen, setMediaTypeChosen] = useState(!!edit);
  const chats = useQuery({
    queryKey: ["chats"],
    queryFn: () => request<Chat[]>("/telegram/chats"),
  });
  const selectedChat = chats.data?.find((chat) => String(chat.id) === form.destination);
  const topics = useQuery({
    queryKey: ["topics", form.destination],
    queryFn: () => request<Topic[]>(`/telegram/topics?destination=${encodeURIComponent(form.destination)}`),
    enabled: !!selectedChat?.forum,
  });
  const defaultChat = useQuery({
    queryKey: ["destination"],
    queryFn: () => request<{ destination: string }>("/telegram/default"),
  });
  useEffect(() => {
    if (!edit && defaultChat.data?.destination && !getValues("destination"))
      setValue("destination", defaultChat.data.destination);
  }, [defaultChat.data, edit, getValues, setValue]);
  const inspect = useMutation({
    mutationFn: () =>
      post<{
        type: "direct" | "hls";
        filename: string;
        size: number;
        width?: number;
        height?: number;
        duration?: number;
        qualities: { id: string; label: string }[];
      }>("/sources/inspect", {
        url: form.url,
        referer: form.referer,
        userAgent: form.userAgent,
        cookie: form.cookie,
      }),
    onSuccess: (source) => {
      if (!mediaTypeChosen && (source.type === "hls" || /\.ts$/i.test(source.filename))) setValue("mediaType", "video");
    },
  });
  const create = useMutation({
    mutationFn: () => {
      const sourceType = inspect.data?.type ?? (edit && form.url === edit.urls.join("\n") ? edit.sourceType : "direct");
      const body = { ...form, url: urls[0], urls, topicId: form.topicId ? Number(form.topicId) : 0, rotation: Number(form.rotation), sourceType, cookie: edit ? (clearCookie ? "" : form.cookie || null) : form.cookie };
      return post(edit ? `/transfers/${edit.id}/edit` : "/transfers", body);
    },
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ["transfers"] });
      close();
    },
  });
  function field(name: keyof typeof form, value: string) {
    setValue(name, value, { shouldDirty: true, shouldValidate: true });
    if (name === "destination") setValue("topicId", "");
    if (name === "mediaType") setMediaTypeChosen(true);
    if (name === "url" && !mediaTypeChosen) {
      try {
        const list = parseURLs(value);
        const pathname = new URL(list[0]).pathname;
        setValue("mediaType", list.length > 1 || /\.(?:ts|m3u8|jpe?g|png|webp)$/i.test(pathname) ? "video" : "document");
      } catch {
        setValue("mediaType", "document");
      }
    }
    if (["url", "referer", "userAgent", "cookie"].includes(name)) {
      setValue("quality", "");
      inspect.reset();
    }
  }
  return (
    <div
      className="overlay"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) close();
      }}
    >
      <div
        className="dialog"
        role="dialog"
        aria-modal="true"
        aria-labelledby="new-title"
      >
        <div className="dialog-heading">
          <div>
            <h2 id="new-title">{edit ? "Sửa tác vụ thất bại" : "Tạo tác vụ truyền tải"}</h2>
            <p>{edit ? "Cập nhật thông tin rồi đưa tác vụ vào hàng đợi." : "Gửi ảnh và video từ URL tới Telegram."}</p>
          </div>
          <button className="icon" aria-label="Đóng" onClick={close}>
            <X size={20} />
          </button>
        </div>
        <form
          onSubmit={handleSubmit(() => create.mutate())}
        >
          <label>
            URL ảnh hoặc video
            <textarea
              rows={3}
              placeholder={"https://example.com/video.mp4\nhttps://example.com/anh.jpg"}
              required
              value={form.url}
              onChange={(e) => field("url", e.target.value)}
            />
            <small>{edit ? "Mỗi link một dòng; tối đa 10 link cho tác vụ này." : "Mỗi link một dòng. Ảnh JPG, PNG, WebP hoặc video; tối đa 100 link, mỗi nhóm tối đa 10 mục."}</small>
          </label>
          {errors.url && <Notice>{errors.url.message}</Notice>}
          <button
            type="button"
            className="text-link inspect-button"
            disabled={urls.length !== 1 || inspect.isPending}
            onClick={() => inspect.mutate()}
          >
            {inspect.isPending
              ? "Đang kiểm tra…"
              : "Kiểm tra nguồn và chất lượng"}
          </button>
          {inspect.error && <Notice>{errorText(inspect.error)}</Notice>}
          {inspect.data && (
            <div className="inspect-result">
              {inspect.data.type === "hls" ? "Nguồn HLS" : "Video trực tiếp"}
              {inspect.data.filename && ` · ${inspect.data.filename}`}
              {inspect.data.size > 0 && ` · ${bytes(inspect.data.size)}`}
              {inspect.data.width && inspect.data.height ? ` · ${inspect.data.width} × ${inspect.data.height}` : " · Không xác định độ phân giải"}
              {inspect.data.duration ? ` · ${formatDuration(inspect.data.duration)}` : ""}
            </div>
          )}
          {inspect.data?.type === "hls" &&
            inspect.data.qualities?.length > 0 && (
              <label>
                Chất lượng
                <select
                  value={form.quality}
                  onChange={(e) => field("quality", e.target.value)}
                >
                  <option value="">Tự động</option>
                  {inspect.data.qualities.map((option) => (
                    <option key={option.id} value={option.id}>
                      {option.label}
                    </option>
                  ))}
                </select>
              </label>
            )}
          <label>
            Đích gửi
            <select
              required
              value={form.destination}
              onChange={(e) => field("destination", e.target.value)}
            >
              <option value="">Chọn cuộc trò chuyện</option>
              <option value="self">Saved Messages</option>
              {chats.data
                ?.filter((chat) => String(chat.id) !== "self")
                .map((chat) => (
                  <option key={chat.id} value={chat.id}>
                    {chat.title}
                  </option>
                ))}
            </select>
          </label>
          {chats.error && (
            <Notice retry={() => void chats.refetch()}>
              Không thể tải danh sách cuộc trò chuyện. {errorText(chats.error)}
            </Notice>
          )}
          {selectedChat?.forum && (
            <label>
              Topic
              <select required value={form.topicId} onChange={(e) => field("topicId", e.target.value)} disabled={topics.isFetching || !!topics.error}>
                <option value="">{topics.isFetching ? "Đang tải topic…" : "Chọn topic"}</option>
                {topics.data?.map((topic) => <option key={topic.id} value={topic.id} disabled={topic.closed}>{topic.title}{topic.closed ? " (đã đóng)" : ""}</option>)}
              </select>
              {topics.error && <Notice retry={() => void topics.refetch()}>Không thể tải topic. {errorText(topics.error)}</Notice>}
              {topics.data?.length === 0 && <small>Group chưa có topic khả dụng.</small>}
            </label>
          )}
          {urls.length > 1 && <p className="muted">{urls.length} mục · {Math.ceil(urls.length / 10)} nhóm. Chú thích và góc xoay áp dụng cho từng nhóm.</p>}
          <div className="form-row">
            <label>
              Tên tệp (tùy chọn)
              <input
                value={form.filename}
                onChange={(e) => field("filename", e.target.value)}
                placeholder="video.mp4"
                disabled={urls.length > 1}
              />
            </label>
            <label>
              Gửi dưới dạng
              <select
                value={form.mediaType}
                onChange={(e) => field("mediaType", e.target.value)}
                disabled={urls.length > 1}
              >
                <option value="document">Tệp</option>
                <option value="video">Ảnh / video</option>
              </select>
            </label>
          </div>
          <label>
            Xoay video
            <select value={form.rotation} onChange={(e) => field("rotation", e.target.value)}>
              <option value="0">Không xoay</option>
              <option value="90">Xoay phải</option>
              <option value="180">Xoay ngang</option>
              <option value="270">Xoay trái</option>
            </select>
            <small>Chỉ xoay video bằng metadata, không mã hóa lại. Ảnh giữ nguyên.</small>
          </label>
          <label>
            Chú thích (tùy chọn)
            <textarea
              rows={2}
              value={form.caption}
              onChange={(e) => field("caption", e.target.value)}
            />
          </label>
          <button
            type="button"
            className="text-link advanced"
            onClick={() => setAdvanced(!advanced)}
          >
            {advanced ? "Ẩn tùy chọn HTTP" : "Tùy chọn HTTP"}
          </button>
          {advanced && (
            <div className="advanced-fields">
              <label>
                Referer
                <input
                  value={form.referer}
                  onChange={(e) => field("referer", e.target.value)}
                />
              </label>
              <label>
                User-Agent
                <input
                  value={form.userAgent}
                  onChange={(e) => field("userAgent", e.target.value)}
                />
              </label>
              <label>
                Cookie
                <input
                  type="password"
                  autoComplete="off"
                  value={form.cookie}
                  onChange={(e) => field("cookie", e.target.value)}
                  disabled={clearCookie}
                />
                {edit?.hasCookie && <small>Để trống để giữ cookie đã lưu; cookie được xóa nếu bạn đổi sang nguồn khác. Kiểm tra nguồn chỉ dùng cookie mới nhập.</small>}
              </label>
              {edit?.hasCookie && <label><input type="checkbox" checked={clearCookie} onChange={(e) => setClearCookie(e.target.checked)} /> Xóa cookie đã lưu</label>}
            </div>
          )}
          {create.error && <Notice>{errorText(create.error)}</Notice>}
          <div className="dialog-actions">
            <button type="button" className="secondary" onClick={close}>
              Đóng
            </button>
              <button className="primary" disabled={create.isPending || (!!selectedChat?.forum && (!form.topicId || topics.isFetching || !!topics.error))}>
              <CloudUpload size={17} />{" "}
              {create.isPending ? (edit ? "Đang lưu…" : "Đang tạo…") : (edit ? "Lưu và thử lại" : "Bắt đầu truyền")}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
function Telegram() {
  const client = useQueryClient();
  const status = useQuery({
    queryKey: ["telegram"],
    queryFn: () => request<Status>("/telegram/status"),
  });
  const chats = useQuery({
    queryKey: ["chats"],
    queryFn: () => request<Chat[]>("/telegram/chats"),
    enabled: !!status.data?.connected,
  });
  const defaultChat = useQuery({
    queryKey: ["destination"],
    queryFn: () => request<{ destination: string }>("/telegram/default"),
    enabled: !!status.data?.connected,
  });
  const [value, setValue] = useState("");
  const [destination, setDestination] = useState("");
  const operation = useMutation({
    mutationFn: ({ path, body }: { path: string; body?: unknown }) =>
      post<Status>(`/telegram/${path}`, body),
    onSuccess: (data) => {
      if (data) client.setQueryData(["telegram"], data);
      setValue("");
      void client.invalidateQueries({ queryKey: ["telegram"] });
      void client.invalidateQueries({ queryKey: ["chats"] });
    },
  });
  const save = useMutation({
    mutationFn: () =>
      request("/telegram/default", {
        method: "PUT",
        body: JSON.stringify({ destination }),
      }),
    onSuccess: () =>
      void client.invalidateQueries({ queryKey: ["destination"] }),
  });
  useEffect(() => {
    if (defaultChat.data) setDestination(defaultChat.data.destination);
  }, [defaultChat.data]);
  const step = status.data?.authStep ?? "phone";
  function submit(e: FormEvent) {
    e.preventDefault();
    const paths = {
      phone: ["auth/start", "phone"],
      code: ["auth/code", "code"],
      password: ["auth/password", "password"],
    } as const;
    if (step === "connected") return;
    const [path, field] = paths[step];
    operation.mutate({ path, body: { [field]: value } });
  }
  return (
    <>
      <Heading
        title="Telegram"
        description="Kết nối tài khoản và quản lý đích gửi."
      />
      <div className="telegram-grid">
        <section className="panel account-panel">
          <div className="panel-heading">
            <div>
              <h2>Tài khoản Telegram</h2>
              <p>Phiên đăng nhập của bạn</p>
            </div>
            <div className="telegram-icon">
              <Send size={21} />
            </div>
          </div>
          {status.isLoading ? (
            <Loading />
          ) : status.error ? (
            <Notice retry={() => void status.refetch()}>
              {errorText(status.error)}
            </Notice>
          ) : status.data?.connected ? (
            <>
              <div className="account">
                <div className="avatar">
                  {(status.data.displayName || "T").slice(0, 1).toUpperCase()}
                </div>
                <div>
                  <strong>
                    {status.data.displayName || "Tài khoản Telegram"}
                  </strong>
                  <span>{status.data.phone || "Đã kết nối"}</span>
                </div>
                <span className="badge completed">
                  <span />
                  Đã kết nối
                </span>
              </div>
              <button
                className="secondary"
                disabled={operation.isPending}
                onClick={() => {
                  if (window.confirm("Ngắt kết nối tài khoản Telegram?"))
                    operation.mutate({ path: "logout" });
                }}
              >
                Ngắt kết nối
              </button>
            </>
          ) : (
            <form onSubmit={submit}>
              <p className="form-intro">
                {step === "phone"
                  ? "Nhập số điện thoại để kết nối tài khoản."
                  : step === "code"
                    ? "Nhập mã xác nhận được Telegram gửi đến bạn."
                    : "Nhập mật khẩu xác minh hai bước."}
              </p>
              <label>
                {step === "phone"
                  ? "Số điện thoại"
                  : step === "code"
                    ? "Mã xác nhận"
                    : "Mật khẩu 2FA"}
                <input
                  required
                  autoComplete="off"
                  type={step === "password" ? "password" : "text"}
                  placeholder={step === "phone" ? "+84..." : ""}
                  value={value}
                  onChange={(e) => setValue(e.target.value)}
                />
              </label>
              <button className="primary" disabled={operation.isPending}>
                {operation.isPending ? "Đang xử lý…" : "Tiếp tục"}
              </button>
            </form>
          )}
          {operation.error && <Notice>{errorText(operation.error)}</Notice>}
        </section>
        <section className="panel destination-panel">
          <div className="panel-heading">
            <div>
              <h2>Đích gửi mặc định</h2>
              <p>Chọn nơi nhận các tệp của bạn</p>
            </div>
          </div>
          {!status.data?.connected ? (
            <div className="empty">
              <span>Kết nối Telegram để xem cuộc trò chuyện.</span>
            </div>
          ) : chats.isLoading || defaultChat.isLoading ? (
            <Loading />
          ) : chats.error || defaultChat.error ? (
            <Notice
              retry={() => {
                void chats.refetch();
                void defaultChat.refetch();
              }}
            >
              {errorText(chats.error || defaultChat.error)}
            </Notice>
          ) : (
            <>
              <label>
                Cuộc trò chuyện
                <select
                  value={destination}
                  onChange={(e) => setDestination(e.target.value)}
                >
                  <option value="">Chọn đích gửi</option>
                  <option value="self">Saved Messages</option>
                  {chats.data
                    ?.filter((chat) => String(chat.id) !== "self")
                    .map((chat) => (
                      <option key={chat.id} value={chat.id}>
                        {chat.title}
                      </option>
                    ))}
                </select>
              </label>
              <button
                className="primary"
                disabled={!destination || save.isPending}
                onClick={() => save.mutate()}
              >
                {save.isPending ? "Đang lưu…" : "Lưu đích gửi"}
              </button>
              {save.error && <Notice>{errorText(save.error)}</Notice>}
              {save.isSuccess && <p className="success">Đã lưu đích gửi.</p>}
            </>
          )}
        </section>
      </div>
    </>
  );
}
export default function App() {
  const client = useQueryClient();
  const session = useQuery({
    queryKey: ["session"],
    queryFn: () => request<{ authenticated: boolean }>("/auth/session"),
    retry: false,
  });
  const authenticated = !!session.data?.authenticated;
  useLiveUpdates(authenticated);
  if (session.isLoading)
    return <div className="screen-message">Đang kết nối…</div>;
  if (
    session.error &&
    !(session.error instanceof ApiError && session.error.status === 401)
  )
    return (
      <div className="screen-message">
        <Notice retry={() => void session.refetch()}>
          {errorText(session.error)}
        </Notice>
      </div>
    );
  if (!authenticated)
    return (
      <Login
        onLogin={() => void client.invalidateQueries({ queryKey: ["session"] })}
      />
    );
  return (
    <Shell
      onLogout={() => {
        client.setQueryData(["session"], { authenticated: false });
        client.removeQueries({
          predicate: (query) => query.queryKey[0] !== "session",
        });
      }}
    />
  );
}
