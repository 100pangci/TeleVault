<script setup lang="ts">
import { ref, computed, watch } from "vue";
import {
  HardDrive,
  Plus,
  RefreshCw,
  Archive,
  ListChecks,
  FileBox,
} from "lucide-vue-next";
import ArchiveUndoButton from "./ArchiveUndoButton.vue";
import CapacityField from "./CapacityField.vue";
import SelectField from "./SelectField.vue";
import StatusBadge from "./StatusBadge.vue";
import ProgressBar from "./ProgressBar.vue";
import EmptyState from "./EmptyState.vue";
import {
  api,
  run,
  t,
  lang,
  text,
  bytes,
  message,
  busy,
  strategyLabel,
  requestLabel,
  requestAllArchives,
  type StorageRequest,
  type StorageStatus,
  type StorageTarget,
  type StorageStrategy,
  type StorageView,
} from "./client";

const ARCHIVE = "/archive",
  NAME = /^[A-Za-z0-9_-]{1,64}$/,
  DEVICE = /^\d+:\d+$/,
  FSTYPE = /^[A-Za-z0-9._+-]{1,64}$/,
  MOUNT = new Set<StorageStrategy>(["mount_auto", "mount_confirm"]);

const props = defineProps<{
  live?: StorageView;
  progress?: { Target: string; Name: string; Size: number; Copied: number };
}>();

const view = ref<StorageView>(),
  draft = ref<StorageTarget[]>([]),
  baseline = ref("");
watch(
  () => props.live,
  (v) => {
    if (
      v &&
      Array.isArray(v.Targets) &&
      Array.isArray(v.Requests) &&
      Array.isArray(v.Files)
    )
      view.value = v;
  },
  { immediate: true },
);

// Keep the countdown on the server clock even if the browser clock is skewed.
// Stop the timer at expiry and on view replacement or component unmount.
const serverNow = ref(0);
watch(
  view,
  (report, _, onCleanup) => {
    if (!report) return;
    const start = performance.now();
    const now = report.ServerNowMS ?? Date.now();
    serverNow.value = now;
    const last = report.Requests.reduce(
      (end, r) => Math.max(end, r.UndoUntilMS ?? 0),
      0,
    );
    if (last <= now) return;
    const timer = window.setInterval(() => {
      serverNow.value = now + performance.now() - start;
      if (serverNow.value >= last) window.clearInterval(timer);
    }, 100);
    onCleanup(() => window.clearInterval(timer));
  },
  { immediate: true },
);
function undoReady(id: string, until: number, now: number) {
  const report = view.value;
  if (!report) return;
  const request = report.Requests.find((r) => r.ID === id && r.UndoPending);
  if (!request) return;
  view.value = {
    ...report,
    ServerNowMS: now,
    Requests: report.Requests.map((r) =>
      r === request ? { ...r, UndoPending: undefined, UndoUntilMS: until } : r,
    ),
  };
}
function undoSeconds(r: StorageRequest) {
  if (r.State !== "approved" || !r.UndoUntilMS) return 0;
  return Math.max(0, Math.min(5, Math.ceil((r.UndoUntilMS - serverNow.value) / 1000)));
}

const isMount = (strategy: string) => MOUNT.has(strategy as StorageStrategy);

function normalized(targets: StorageTarget[]) {
  return targets.map((v) => ({
    Name: v.Name,
    Path: v.Path,
    Strategy: v.Strategy,
    Device: isMount(v.Strategy) ? v.Device : "",
    FSType: isMount(v.Strategy) ? v.FSType : "",
    MinFree: Number(v.MinFree) || 0,
  }));
}
const payload = computed(() => normalized(draft.value)),
  dirty = computed(() => JSON.stringify(payload.value) !== baseline.value);

function pathError(path: string, mount: boolean) {
  if (!path.startsWith("/") || path === "/")
    return t(
      "请输入规范化的绝对路径",
      "Enter a normalized absolute path",
      "請輸入規範化的絕對路徑",
    );
  const parts = path.split("/");
  if (
    parts
      .slice(1)
      .some(
        (p) =>
          p === "" ||
          p === "." ||
          p === ".." ||
          p.includes("\\") ||
          /[\p{Cc}\p{Cf}\p{Co}\p{Cs}]/u.test(p),
      )
  )
    return t(
      "路径不能包含反斜杠、空段、.、.. 或控制字符",
      "Path cannot contain backslashes, empty, . or .. segments or control characters",
      "路徑不能包含反斜線、空段、.、.. 或控制字元",
    );
  if (mount && !path.startsWith(ARCHIVE + "/"))
    return t(
      "挂载策略只能使用 /archive 的子目录",
      "Mount strategies require a subdirectory below /archive",
      "掛載策略只能使用 /archive 的子目錄",
    );
  if (!mount && path !== ARCHIVE && !path.startsWith(ARCHIVE + "/"))
    return t(
      "直接策略只能使用 /archive 或其下级目录",
      "Direct strategies allow /archive or its subdirectories",
      "直接策略只能使用 /archive 或其下級目錄",
    );
  return "";
}

const errors = computed(() =>
  draft.value.map((v) => {
    const list: string[] = [];
    if (!NAME.test(v.Name))
      list.push(
        t(
          "名称需为 1–64 位字母、数字、_ 或 -",
          "Name must be 1–64 letters, digits, _ or -",
          "名稱需為 1–64 位字母、數字、_ 或 -",
        ),
      );
    else if (draft.value.filter((w) => w.Name === v.Name).length > 1)
      list.push(t("名称重复", "Duplicate name", "名稱重複"));
    const path = pathError(v.Path, isMount(v.Strategy));
    if (path) list.push(path);
    if (isMount(v.Strategy)) {
      if (!DEVICE.test(v.Device))
        list.push(
          t(
            "挂载策略需填写设备号 major:minor",
            "Mount strategies require a major:minor device",
            "掛載策略需填寫裝置號 major:minor",
          ),
        );
      if (!FSTYPE.test(v.FSType))
        list.push(
          t(
            "挂载策略需填写文件系统类型",
            "Mount strategies require a filesystem type",
            "掛載策略需填寫檔案系統類型",
          ),
        );
    }
    if (!Number.isSafeInteger(Number(v.MinFree)) || Number(v.MinFree) < 0)
      list.push(
        t(
          "最低可用空间必须为非负整数",
          "Minimum free space must be a non-negative integer",
          "最低可用空間必須為非負整數",
        ),
      );
    return list;
  }),
);
const valid = computed(
    () => draft.value.length > 0 && errors.value.every((v) => v.length === 0),
  ),
  canSave = computed(() => valid.value && dirty.value);

function adopt(v: StorageView, reset: boolean) {
  view.value = v;
  if (reset) {
    draft.value = (v.Targets || []).map((v) => ({ ...v }));
    baseline.value = JSON.stringify(normalized(draft.value));
  }
}
async function load() {
  adopt(await api<StorageView>("storage"), true);
}
async function refresh() {
  const v = await api<StorageView>("storage");
  if (dirty.value) view.value = v;
  else adopt(v, true);
}
function result(value: StorageView) {
  return value && Array.isArray(value.Targets);
}
async function save() {
  if (!canSave.value) return;
  const res = await api<StorageView>("storage_save", {
    Targets: payload.value,
  });
  if (result(res)) adopt(res, true);
  else adopt(await api<StorageView>("storage"), true);
  message.value = t("存储目标已保存", "Targets saved", "儲存目標已儲存");
}
async function decide(op: "confirm" | "decline" | "retry" | "cancel" | "undo", id: string) {
  const res = await api<StorageView>("storage_" + op, { ID: id });
  if (result(res)) view.value = res;
  else view.value = await api<StorageView>("storage");
  if (op === "undo") {
    message.value = t(
      "已撤销本次批准，暂存文件已保留",
      "Approval undone. Staged files retained.",
      "已撤銷本次批准，暫存檔案已保留",
    );
    return;
  }
  message.value =
    op === "confirm"
      ? t("已批准归档", "Archive approved", "已批准歸檔")
      : op === "decline"
        ? t("已拒绝归档", "Archive declined", "已拒絕歸檔")
        : op === "cancel"
          ? t("已请求取消归档，保留暂存文件", "Archive cancellation requested; staging retained", "已請求取消歸檔，保留暫存檔案")
          : t("已重新排队", "Archive queued again", "已重新排隊");
}
function changed(target: StorageTarget) {
  if (!isMount(target.Strategy)) {
    target.Device = "";
    target.FSType = "";
    return;
  }
  if (!target.Path.startsWith(ARCHIVE + "/")) {
    const leaf = NAME.test(target.Name) ? target.Name : "media";
    target.Path = ARCHIVE + "/" + leaf;
  }
}
function add() {
  const names = new Set(draft.value.map((v) => v.Name));
  let name = "media";
  for (let i = 2; names.has(name); i++) name = "media" + i;
  draft.value.push({
    Name: name,
    Path: ARCHIVE,
    Strategy: "direct",
    Device: "",
    FSType: "",
    MinFree: 0,
  });
}
const strategies = computed(() =>
  (["direct", "mount_auto", "mount_confirm"] as StorageStrategy[]).map(
    (value) => ({ value, label: strategyLabel(value) }),
  ),
);
const target = (name: string) =>
    view.value?.Targets.find((v) => v.Name === name),
  status = (name: string) => view.value?.Status?.[name],
  mismatched = (name: string, s?: StorageStatus) => {
    const c = target(name);
    return (
      !!c &&
      !!s &&
      isMount(c.Strategy) &&
      ((!!c.Device && !!s.Device && c.Device !== s.Device) ||
        (!!c.FSType && !!s.FSType && c.FSType !== s.FSType))
    );
  },
  names = computed(() => {
    const set = new Set((view.value?.Targets || []).map((v) => v.Name));
    for (const name of Object.keys(view.value?.Status || {})) set.add(name);
    return [...set].filter(Boolean);
  }),
  requests = computed(() => view.value?.Requests || []),
  files = computed(() => view.value?.Files || []);
function when(value: number | string) {
  if (value == null || value === "") return "—";
  const date =
    typeof value === "number"
      ? new Date(value > 1e12 ? value : value * 1000)
      : new Date(value);
  return Number.isNaN(date.getTime())
    ? String(value)
    : date.toLocaleString(lang.value);
}
const sectionLinks = computed(
  () =>
    [
      ["mounts", t("挂载状态", "Mount status", "掛載狀態"), HardDrive],
      ["requests", t("归档审批", "Archive approvals", "歸檔審批"), ListChecks],
      ["targets", t("目标配置", "Target configuration", "目標設定"), FileBox],
      ["files", t("文件记录", "File records", "檔案記錄"), Archive],
    ] as const,
);
function jump(id: string) {
  const section = document.getElementById("storage-" + id);
  section?.focus({ preventScroll: true });
  section?.scrollIntoView({ block: "start" });
}
function mountLabel(name: string) {
  const s = status(name),
    c = target(name);
  if (!s) return t("等待检测", "Awaiting probe", "等待偵測");
  if (s.Ready) return t("就绪", "Ready", "就緒");
  if (c && s.Identity && s.Free < c.MinFree)
    return t("空间不足", "Insufficient space", "空間不足");
  if (c && isMount(c.Strategy) && !s.FSType)
    return t("未验证挂载", "Mount not verified", "未驗證掛載");
  if (c && isMount(c.Strategy) && s.Device && s.Device !== c.Device)
    return t("设备不匹配", "Device mismatch", "裝置不符");
  if (c && isMount(c.Strategy) && s.FSType && s.FSType !== c.FSType)
    return t("文件系统不匹配", "Filesystem mismatch", "檔案系統不符");
  return t("不可用", "Not ready", "不可用");
}
// A wizard save can mount this page before the shared action lock releases.
let started = false;
watch(
  busy,
  (working) => {
    if (!working && !started) {
      started = true;
      const previousMessage = message.value;
      void run(async () => {
        await load();
        message.value = previousMessage;
      });
    }
  },
  { immediate: true },
);
</script>
<template>
  <div
    class="storage-nav"
    role="group"
    :aria-label="t('存储分区', 'Storage sections', '儲存分區')"
  >
    <button
      v-for="[id, title, icon] in sectionLinks"
      :key="id"
      class="plain"
      @click="jump(id)"
    >
      <component :is="icon" aria-hidden="true" />{{ title }}
    </button>
  </div>
  <div class="storage-layout">
    <section
      class="panel storage-section storage-mounts"
      id="storage-mounts"
      tabindex="-1"
    >
      <div class="row">
        <HardDrive aria-hidden="true" />
        <h2>{{ t("运行状态", "Live status", "執行狀態") }}</h2>
      </div>
      <EmptyState
        v-if="!names.length"
        :title="t('暂无运行状态', 'No live status', '暫無執行狀態')"
      />
      <div class="storage-status-list">
        <article
          v-for="name in names"
          :key="'status-' + name"
          data-testid="status"
        >
          <div class="row">
            <strong>{{ name }}</strong>
            <span class="badge" v-if="target(name)">{{
              strategyLabel(target(name)?.Strategy || "")
            }}</span>
            <StatusBadge
              :tone="
                status(name)?.Ready
                  ? 'success'
                  : status(name)
                    ? 'error'
                    : 'neutral'
              "
              >{{ mountLabel(name) }}</StatusBadge
            >
          </div>
          <p>
            {{ bytes(status(name)?.Free) }} / {{ bytes(status(name)?.Total) }} ·
            {{ status(name)?.Device || "—" }} ·
            {{ status(name)?.FSType || "—" }}
          </p>
          <small
            v-if="
              target(name) &&
              isMount(target(name)!.Strategy) &&
              status(name)?.Ready
            "
            >{{ t("已验证挂载", "Verified mount", "已驗證掛載") }}</small
          >
          <ProgressBar
            :value="
              status(name)?.Total != null && status(name)?.Free != null
                ? Math.max(0, status(name)!.Total - status(name)!.Free)
                : undefined
            "
            :max="status(name)?.Total"
            :label="t('已用容量', 'Used capacity', '已用容量')"
          />
          <p class="problem" v-if="mismatched(name, status(name))">
            {{
              t(
                "设备或文件系统与配置不符",
                "Device or filesystem differs from the configuration",
                "裝置或檔案系統與設定不符",
              )
            }}
          </p>
        </article>
      </div>
    </section>
    <section
      class="panel storage-section storage-requests"
      id="storage-requests"
      tabindex="-1"
    >
      <div class="row">
        <ListChecks aria-hidden="true" />
        <h2>{{ t("归档请求", "Archive requests", "歸檔請求") }}</h2>
        <span class="badge"
          >{{ requests.filter((r) => r.State === "pending").length }}
          {{ t("待审批", "pending", "待審批") }}</span
        >
        <span class="spacer" />
        <button
          class="tonal"
          @click="
            run(async () => {
              if (await requestAllArchives()) await refresh();
            }, $event)
          "
        >
          <Archive aria-hidden="true" />{{
            t("全部归档", "Archive all", "全部歸檔")
          }}
        </button>
      </div>
      <EmptyState
        v-if="!requests.length"
        :title="t('暂无归档请求', 'No archive requests', '暫無歸檔請求')"
      />
      <div class="storage-request-list">
        <article
          v-for="request in requests"
          :key="request.ID"
          data-testid="request"
        >
          <div class="row">
            <strong>{{ request.ID }}</strong>
            <span class="badge">{{ request.Target }}</span>
            <StatusBadge :state="request.State">{{
              requestLabel(request.State)
            }}</StatusBadge>
          </div>
          <p>{{ request.Path }}</p>
          <p>
            {{ t("文件", "Files", "檔案") }} {{ request.Count }} ·
            {{ bytes(request.Bytes) }} ·
            {{ t("请求时可用", "Free at request", "請求時可用") }}
            {{ bytes(request.Free) }}
          </p>
          <div class="row" v-if="request.State === 'pending'">
            <button @click="run(() => decide('confirm', request.ID), $event)">
              {{ t("批准", "Confirm", "批准") }}</button><button
              class="danger"
              @click="run(() => decide('decline', request.ID), $event)"
            >
              {{ t("拒绝", "Decline", "拒絕") }}
            </button>
          </div>
          <div class="row" v-else-if="request.State === 'declined' || request.State === 'cancelled'">
            <button
              class="tonal"
              @click="run(() => decide('retry', request.ID), $event)"
            >
              {{ t("重试", "Retry", "重試") }}
            </button>
          </div>
          <div class="row" v-if="request.UndoPending || undoSeconds(request)">
            <ArchiveUndoButton
              :grant="request.ID"
              :awaiting-render="!!request.UndoPending"
              @ready="undoReady"
              @click="run(() => decide('undo', request.ID), $event)"
            />
            <span v-if="request.UndoPending">
              {{ t(
                "网页或 Telegram 显示撤销按钮后开始计时。30 秒内两端都未就绪将自动撤销批准。",
                "The timer starts when the WebUI or Telegram is ready. If neither is ready within 30 seconds, approval is revoked.",
                "網頁或 Telegram 顯示撤銷按鈕後開始計時。30 秒內兩端都未就緒將自動撤銷批准。",
              ) }}
            </span>
            <span v-else role="timer">
              {{ t(
                `将在 ${undoSeconds(request)} 秒后开始归档`,
                `Archiving starts in ${undoSeconds(request)} s`,
                `將在 ${undoSeconds(request)} 秒後開始歸檔`,
              ) }}
            </span>
          </div>
          <div class="row" v-else-if="request.RunID && request.State !== 'cancelled'">
            <button class="danger" @click="run(() => decide('cancel', request.RunID!), $event)">
              {{ t("取消本次归档", "Cancel archive batch", "取消本次歸檔") }}
            </button>
          </div>
          <p v-if="request.State === 'cancelled'">
            {{ t("剩余任务已取消，暂存文件保留。「全部归档」会跳过它们。新下载不受影响。", "Staged files are retained. Archive all skips this cancelled batch. New downloads are unaffected.", "剩餘任務已取消，暫存檔案保留。「全部歸檔」會跳過它們。新下載不受影響。") }}
          </p>
        </article>
      </div>
    </section>
    <section
      class="panel storage-section storage-targets"
      id="storage-targets"
      tabindex="-1"
    >
      <div class="row">
        <HardDrive aria-hidden="true" />
        <h2>{{ t("存储目标", "Storage targets", "儲存目標") }}</h2>
        <span class="spacer"></span>
        <button class="tonal" @click="add">
          <Plus aria-hidden="true" />{{
            t("添加目标", "Add target", "新增目標")
          }}</button
        ><button class="tonal" @click="run(refresh, $event)">
          <RefreshCw aria-hidden="true" />{{ t("刷新", "Refresh", "重新整理") }}
        </button>
      </div>
      <p>
        <small>{{
          t(
            "direct 可使用 /archive 或其下级目录；mount_auto 与 mount_confirm 必须使用 /archive 的子目录，并填写设备号 major:minor 和文件系统类型。",
            "direct may use /archive or a subdirectory; mount_auto and mount_confirm require a subdirectory below /archive plus a major:minor device and filesystem type.",
            "direct 可使用 /archive 或其下級目錄；mount_auto 與 mount_confirm 必須使用 /archive 的子目錄，並填寫裝置號 major:minor 和檔案系統類型。",
          )
        }}</small>
      </p>
      <p v-if="!draft.length">
        {{
          t(
            "尚未配置存储目标",
            "No storage targets configured",
            "尚未設定儲存目標",
          )
        }}
      </p>
      <p class="problem" v-if="!draft.length">
        {{
          t(
            "至少需要一个存储目标",
            "At least one storage target is required",
            "至少需要一個儲存目標",
          )
        }}
      </p>
      <div class="storage-target-grid">
        <article v-for="(item, i) in draft" :key="i" data-testid="target">
          <div class="row">
            <strong>{{ item.Name || t("未命名", "Unnamed", "未命名") }}</strong>
            <span class="badge">{{ strategyLabel(item.Strategy) }}</span>
            <span class="spacer"></span>
            <button class="danger" @click="draft.splice(i, 1)">
              {{ t("移除", "Remove", "移除") }}
            </button>
          </div>
          <div class="grid target-fields">
            <label
              >{{ t("名称", "Name", "名稱")
              }}<input
                v-model.trim="item.Name"
                pattern="[A-Za-z0-9_-]{1,64}"
                required
            /></label>
            <label
              >{{ t("策略", "Strategy", "策略")
              }}<SelectField
                v-model="item.Strategy"
                :label="t('策略', 'Strategy', '策略')"
                :options="strategies"
                @change="changed(item)"
            /></label>
            <label
              >{{ t("路径", "Path", "路徑")
              }}<input
                v-model.trim="item.Path"
                :placeholder="ARCHIVE + '/' + (item.Name || 'media')"
                required
            /></label>
            <label v-if="isMount(item.Strategy)"
              >{{ t("设备号", "Device", "裝置號")
              }}<input v-model.trim="item.Device" placeholder="8:1" required
            /></label>
            <label v-if="isMount(item.Strategy)"
              >{{ t("文件系统", "Filesystem", "檔案系統")
              }}<input v-model.trim="item.FSType" placeholder="ext4" required
            /></label>
            <CapacityField
              :label="t('最低可用空间', 'Minimum free space', '最低可用空間')"
              v-model="item.MinFree"
              :exact="view?.MinFreeExact?.[item.Name]"
            />
          </div>
          <p class="problem" v-for="issue in errors[i]" :key="issue">
            {{ issue }}
          </p>
        </article>
      </div>
      <div class="row target-actions">
        <button :disabled="!canSave" @click="run(save, $event)">
          {{ t("保存目标", "Save targets", "儲存目標設定") }}</button><small
          v-if="dirty"
          >{{ t("有未保存的更改", "Unsaved changes", "有未儲存的變更") }}</small
        >
      </div>
      <div class="storage-default" v-if="$slots['default-target']">
        <div class="section-heading">
          <h3>
            {{ t("默认归档目标", "Default archive target", "預設歸檔目標") }}
          </h3>
          <p>
            {{
              t(
                "未指定目标的下载任务使用此配置。",
                "Used for download tasks without an explicit target.",
                "未指定目標的下載任務使用此設定。",
              )
            }}
          </p>
        </div>
        <slot name="default-target" />
      </div>
    </section>
    <section
      class="panel storage-section storage-files"
      id="storage-files"
      tabindex="-1"
    >
      <div class="row">
        <Archive aria-hidden="true" />
        <h2>{{ t("文件", "Files", "檔案") }}</h2>
      </div>
      <article v-if="progress">
        <div class="row">
          <StatusBadge state="ARCHIVING">{{
            t("正在归档", "Archiving", "正在歸檔")
          }}</StatusBadge><strong>{{ progress.Target }}</strong>
        </div>
        <p>
          {{ progress.Name }} · {{ bytes(progress.Copied) }} /
          {{ bytes(progress.Size) }}
        </p>
        <ProgressBar
          :value="progress.Copied"
          :max="progress.Size"
          :label="progress.Name"
        />
      </article>
      <EmptyState
        v-if="!files.length"
        :title="t('暂无文件', 'No files', '暫無檔案')"
      />
      <div class="storage-records">
        <article
          v-for="(file, i) in files"
          :key="file.Target + file.Name + i"
          data-testid="file"
        >
          <div class="row">
            <strong>{{ file.Name }}</strong>
            <span class="badge">{{ file.Target }}</span>
            <StatusBadge :state="file.State" :task-error="file.Error" />
          </div>
          <p>{{ bytes(file.Size) }} · {{ when(file.Updated) }}</p>
        </article>
      </div>
    </section>
  </div>
</template>
