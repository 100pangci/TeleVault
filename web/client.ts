import { ref, watch } from "vue";
export const lang = ref(
  localStorage.getItem("language") ||
    (navigator.language.startsWith("zh")
      ? /TW|HK|Hant/.test(navigator.language)
        ? "zh-TW"
        : "zh-CN"
      : "en"),
);
export const t = (cn: string, en: string, tw = cn) =>
  lang.value === "en" ? en : lang.value === "zh-TW" ? tw : cn;
export const csrf = ref(""),
  busy = ref(false),
  message = ref(""),
  failure = ref("");
export async function api<T = any>(
  path: string,
  body: unknown = {},
): Promise<T> {
  const r = await fetch(
    "/api/" + path,
    path === "session"
      ? {}
      : {
          method: "POST",
          headers: { "Content-Type": "application/json", "X-CSRF": csrf.value },
          body: JSON.stringify(body),
        },
  );
  if (r.status === 401) csrf.value = "";
  if (!r.ok) throw Error((await r.text()).trim());
  return r.json();
}
export const loadingVisible = ref(false);
let timer: ReturnType<typeof setTimeout>;
watch(busy, (value) => {
  clearTimeout(timer);
  if (value)
    timer = setTimeout(() => {
      loadingVisible.value = true;
    }, 180);
  else loadingVisible.value = false;
});
let running = 0;
export async function run(fn: () => Promise<unknown>, event?: Event) {
  const control =
    event?.type === "submit"
      ? (event as SubmitEvent).submitter
      : event?.currentTarget;
  const button = control instanceof HTMLButtonElement ? control : undefined;
  if (button?.dataset.pending) return;
  if (button) {
    button.dataset.pending = "true";
    button.setAttribute("aria-busy", "true");
  }
  busy.value = ++running > 0;
  message.value = "";
  failure.value = "";
  try {
    await fn();
  } catch (err) {
    failure.value = (err as Error).message;
  } finally {
    if (button) {
      delete button.dataset.pending;
      button.removeAttribute("aria-busy");
    }
    busy.value = --running > 0;
  }
}
export function bytes(n?: number) {
  if (typeof n !== "number" || !Number.isFinite(n) || n < 0) return "—";
  const i = Math.max(0, Math.min(4, Math.floor(Math.log2(n || 1) / 10)));
  return (
    (n / 1024 ** i).toFixed(i ? 1 : 0) +
    " " +
    ["B", "KiB", "MiB", "GiB", "TiB"][i]
  );
}
export interface Settings {
  Revision: number;
  Step: number;
  Key: string;
  Token: string;
  WebAPI: string;
  Socks: string;
  Backend: string;
  Stage: string;
  Users: number[];
  Owner: number;
  Threads: number;
  Limit: number;
  MaxBytes: number;
  ReserveBytes: number;
}
export interface Task {
  id: string;
  backend: string;
  state: string;
  user: number;
  source: { peer: string; first: number };
  attempts: number;
  speed: number;
  bytes: number;
  total: number;
  error: string;
  can_refuse?: boolean;
  file_count?: number;
  cleaned?: boolean;
  cleaning?: boolean;
  files: { name: string; size: number; archived: boolean; cleaned: boolean }[];
}
export type StorageStrategy = "direct" | "mount_auto" | "mount_confirm";
export interface StorageTarget {
  Name: string;
  Path: string;
  Strategy: StorageStrategy;
  Device: string;
  FSType: string;
  MinFree: number;
}
export interface StorageStatus {
  Identity: string;
  Ready: boolean;
  Free: number;
  Total: number;
  Device: string;
  FSType: string;
}
export interface StorageRequest {
  ID: string;
  RunID?: string;
  UndoUntilMS?: number;
  UndoPending?: "web" | "telegram";
  Target: string;
  Path: string;
  Count: number;
  Bytes: number;
  Free: number;
  State: string;
}
export interface StorageFile {
  Target: string;
  Name: string;
  Size: number;
  State: string;
  Error?: string;
  Updated: number | string;
}
export interface StorageView {
  ServerNowMS?: number;
  Targets: StorageTarget[];
  Status: Record<string, StorageStatus>;
  Requests: StorageRequest[];
  Files: StorageFile[];
  MinFreeExact?: Record<string, string>;
}
export const strategyLabel = (s: string) =>
  (
    ({
      direct: t("直接写入", "Direct", "直接寫入"),
      mount_auto: t("挂载 · 自动归档", "Mount · auto", "掛載 · 自動歸檔"),
      mount_confirm: t("挂载 · 确认归档", "Mount · confirm", "掛載 · 確認歸檔"),
    }) as Record<string, string>
  )[s] || s;
export const requestLabel = (s: string) =>
  (
    ({
      pending: t("待确认", "Pending", "待確認"),
      declined: t("已拒绝", "Declined", "已拒絕"),
      approved: t("已批准", "Approved", "已批准"),
      cancelled: t("已取消", "Cancelled", "已取消"),
      waiting: t("等待存储或确认", "Waiting for storage or confirmation", "等待儲存或確認"),
    }) as Record<string, string>
  )[s] || s;
export const labels = () =>
  ({
    logged_in: t("本地会话已登录", "Signed in locally", "本機工作階段已登入"),
    logged_out: t("未登录", "Signed out", "未登入"),
    pending: t("等待输入", "Pending", "等待輸入"),
    unverified: t("会话未验证", "Unverified session", "工作階段未驗證"),
    cleanup: t(
      "清理失败，请稍后重试",
      "Cleanup failed. Try again later.",
      "清理失敗，請稍後重試",
    ),
    unauthorized: t("无权操作", "Access denied", "無權操作"),
    not_found: t("未找到任务", "Task not found", "找不到任務"),
    internal: t("内部错误", "Internal error", "內部錯誤"),
    session: t("会话已过期", "Session expired", "工作階段已過期"),
    save: t("保存失败", "Save failed", "儲存失敗"),
    credentials: t(
      "密码不正确或长度不符合要求",
      "Invalid credentials or length",
      "密碼不正確或長度不符",
    ),
    limited: t(
      "尝试过多，请稍后重试",
      "Too many attempts. Try again in a minute.",
      "嘗試過多，請稍後重試",
    ),
    unsafe_capacity: t(
      "容量必须为可精确表示的整数字节值",
      "Capacity must be an exactly representable integer byte value",
      "容量必須為可精確表示的整數位元組值",
    ),
    invalid: t(
      "请检查输入值和范围",
      "Check the input and limits",
      "請檢查輸入值和範圍",
    ),
    conflict: t(
      "状态已改变，请刷新",
      "State changed. Reload this page.",
      "狀態已變更，請重新整理",
    ),
    busy: t(
      "正在执行其他操作",
      "Another operation is in progress",
      "正在執行其他操作",
    ),
    storage: t(
      "存储目标不可用或策略不被允许",
      "Storage target unavailable or not allowed",
      "儲存目標不可用或策略遭拒",
    ),
    proxy: t(
      "请检查 WebAPI、节点、路由和 SOCKS5",
      "Check WebAPI, node, routing and SOCKS5",
      "請檢查 WebAPI、節點、路由與 SOCKS5",
    ),
    telegram: t(
      "主账号不可用，请检查 tdl 和代理",
      "Account unavailable. Check tdl and proxy.",
      "主帳號無法使用，請檢查 tdl 與代理",
    ),
    bot: t(
      "请检查 Bot Token 和代理",
      "Check Bot Token and proxy",
      "請檢查 Bot Token 和代理",
    ),
    incomplete: t(
      "环境检查未通过",
      "Environment check failed",
      "環境檢查未通過",
    ),
    stage_busy: t(
      "请先处理现有任务",
      "Finish existing tasks first",
      "請先處理現有任務",
    ),
    database: t(
      "任务数据库不可用",
      "Task database unavailable",
      "任務資料庫無法使用",
    ),
    QUEUED: t("排队中", "Queued", "排隊中"),
    CONFIRM: t("待确认", "Awaiting confirmation", "待確認"),
    RESOLVING: t("解析中", "Resolving", "解析中"),
    DOWNLOADING: t("下载中", "Downloading", "下載中"),
    RETRY_WAIT: t("等待重试", "Retry pending", "等待重試"),
    FAILED: t("失败", "Failed", "失敗"),
    CANCELLED: t("已取消", "Cancelled", "已取消"),
    WAITING_FOR_VOLUME: t("等待挂载", "Waiting for volume", "等待掛載"),
    STAGED: t("已暂存", "Staged", "已暫存"),
    ARCHIVING: t("归档中", "Archiving", "歸檔中"),
    COMPLETED: t("已完成", "Completed"),
    PAUSED: t("已暂停", "Paused", "已暫停"),
    pause: t("暂停", "Pause", "暫停"),
    resume: t("继续", "Resume", "繼續"),
    cancel: t("取消", "Cancel"),
    retry: t("重试", "Retry", "重試"),
    refuse: t("拒绝归档", "Refuse archive", "拒絕歸檔"),
    archive: t("立即归档", "Archive now", "立即歸檔"),
    clean: t("清理暂存", "Clean staging", "清理暫存"),
    confirm: t("确认", "Confirm", "確認"),
    capacity: t("暂存容量不足", "Staging full", "暫存容量不足"),
    offline: t("离线", "Offline", "離線"),
    download: t("下载失败", "Download failed", "下載失敗"),
    too_large: t("文件过大", "File too large", "檔案過大"),
    retry_limit: t("超出重试次数", "Retry limit exceeded", "超出重試次數"),
    forward: t("转发关联失败", "Forward mismatch", "轉發關聯失敗"),
  }) as Record<string, string>;
export const text = (key?: string) => (key ? labels()[key] || key : "");

// Archive decisions are task reasons, not generic action or API error keys.
export const isArchiveWait = (code?: string) =>
  code === "confirm" || code === "declined" || code === "archive_held" || code === "archive_refused";
export function taskStateText(state?: string, code?: string) {
  if (state === "WAITING_FOR_VOLUME") {
    if (code === "confirm")
      return t("等待确认归档", "Awaiting archive confirmation", "等待確認歸檔");
    if (code === "archive_refused")
      return t("已拒绝归档", "Archive refused", "已拒絕歸檔");
    if (code === "archive_held")
      return t("本批次已取消", "Batch cancelled", "本批次已取消");
    if (code === "declined")
      return t("已暂缓归档", "Archive deferred", "已暫緩歸檔");
  }
  return text(state);
}
export function taskErrorText(code?: string) {
  switch (code) {
    case "confirm":
      return t(
        "等待确认归档，文件已暂存。",
        "Waiting for archive confirmation. Files are staged.",
        "等待確認歸檔，檔案已暫存。",
      );
    case "archive_refused":
      return t(
        "已保留暂存文件。「全部归档」会跳过此任务，点「立即归档」可恢复。",
        "Staged files retained. Archive all skips this task. Choose Archive now to include it again.",
        "已保留暫存檔案。「全部歸檔」會跳過此任務，點「立即歸檔」可恢復。",
      );
    case "archive_held":
      return t(
        "本批次归档已取消，暂存文件保留，可单独重试。",
        "Batch cancelled. Staged files are retained until retry.",
        "本批次歸檔已取消，暫存檔案保留，可單獨重試。",
      );
    case "declined":
      return t(
        "本次挂载已暂缓归档，可在网页重试。",
        "Archive declined for this mount; retry from the web UI.",
        "本次掛載已暫緩歸檔，可在網頁重試。",
      );
    case "storage":
      return t(
        "存储服务不可用，文件已暂存，等待归档。",
        "Storage unavailable. Files are staged and waiting for archiving.",
        "儲存服務無法使用，檔案已暫存，等待歸檔。",
      );
    default:
      return text(code);
  }
}

// Native modal dialogs keep focus and cancellation behavior consistent.
export const confirmation = ref<{ title: string; description: string }>();
let settleConfirmation: ((value: boolean) => void) | undefined;
export function confirmAction(title: string, description: string) {
  if (confirmation.value) return Promise.resolve(false);
  return new Promise<boolean>((resolve) => {
    settleConfirmation = resolve;
    confirmation.value = { title, description };
  });
}
export function resolveConfirmation(value: boolean) {
  settleConfirmation?.(value);
  settleConfirmation = undefined;
  confirmation.value = undefined;
}

// Sanitized management API read models. Credentials remain write-only.
export interface BuildInfo {
  Version: string;
  Revision: string;
  Go: string;
  Platform: string;
  Modified: boolean;
}
export interface ConfigView {
  Build?: BuildInfo;
  Settings: Settings;
  HasKey: boolean;
  HasToken: boolean;
  Stages: string[];
  CanRollback: boolean;
  Enabled: boolean;
  MaxBytesExact?: string;
  ReserveBytesExact?: string;
}
export interface ProxyNode {
  ID: string;
  Name: string;
}
export interface LoginView {
  State?: string;
  Account?: { ID: number; Username: string };
  Pending?: boolean;
  Prompt?: string;
  QR?: string;
  Failed?: boolean;
}
export interface Snapshot {
  Login?: LoginView;
  Tasks?: Task[];
  Speed?: number;
  Running?: number;
  Waiting?: number;
  Files?: number;
  Bytes?: number;
  Free?: number;
  Bot?: string;
  Online?: boolean;
  Proxy?: { Version: string; Node: string; NodeID?: string; Healthy: boolean };
  TDL?: string;
  Error?: string;
  Storage?: StorageView;
  Subscriptions?: { Enabled: number; LastUpdate: number };
  ArchiveProgress?: {
    Target: string;
    Name: string;
    Size: number;
    Copied: number;
  };
}

export interface Totals {
  DownloadBytes: string;
  DownloadFiles: string;
  ArchiveBytes: string;
  ArchiveFiles: string;
}
export interface LogEvent {
  ID: number;
  Timestamp: string;
  Level: string;
  Module: string;
  Event: string;
  Message: string;
  TaskID?: string;
}
export interface LogPage {
  Entries: LogEvent[];
  Cursor: number;
  More: boolean;
}

export async function requestAllArchives() {
  const title = t("全部归档", "Archive all", "全部歸檔");
  if (
    !(await confirmAction(
      title,
      t(
        "请求所有已暂存任务归档（不限当前筛选和分页），跳过已取消或拒绝的任务。需要确认的挂载仍需主人批准，可在 Telegram 或存储目标页确认。",
        "Request archiving for all staged tasks, across all filters and pages. Cancelled and refused tasks are skipped. Mounts that require confirmation still need approval in Telegram or Storage targets.",
        "請求所有已暫存任務歸檔（不限目前篩選和分頁），跳過已取消或拒絕的任務。需要確認的掛載仍需擁有者批准，可在 Telegram 或儲存目標頁確認。",
      ),
    ))
  )
    return false;
  const result = await api<{ Tasks: number; Files: number; Targets: number }>(
    "tasks/archive_all",
  );
  message.value = result.Tasks
    ? t(
        `已请求归档 ${result.Tasks} 个任务 · ${result.Files} 个文件`,
        `Archive requested: ${result.Tasks} tasks · ${result.Files} files`,
        `已請求歸檔 ${result.Tasks} 個任務 · ${result.Files} 個檔案`,
      )
    : t("暂无待归档任务", "No staged tasks to archive", "暫無待歸檔任務");
  return true;
}
