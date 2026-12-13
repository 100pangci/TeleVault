<script setup lang="ts">
import { ref, computed, onMounted, watch } from "vue";
import {
  api,
  run,
  t,
  lang,
  text,
  bytes,
  message,
  strategyLabel,
  requestLabel,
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
async function decide(op: "confirm" | "decline" | "retry", id: string) {
  const res = await api<StorageView>("storage_" + op, { ID: id });
  if (result(res)) view.value = res;
  else view.value = await api<StorageView>("storage");
  message.value =
    op === "confirm"
      ? t("已批准归档", "Archive approved", "已批准歸檔")
      : op === "decline"
        ? t("已拒绝归档", "Archive declined", "已拒絕歸檔")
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
const target = (name: string) => draft.value.find((v) => v.Name === name),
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
    const set = new Set(draft.value.map((v) => v.Name));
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
onMounted(() => run(load));
</script>
<template>
  <div class="row">
    <h3>{{ t("存储目标", "Storage targets", "儲存目標") }}</h3>
    <span class="spacer"></span>
    <button class="tonal" @click="add">
      {{ t("添加目标", "Add target", "新增目標") }}</button><button
      class="tonal"
      @click="run(refresh)"
    >
      {{ t("刷新", "Refresh", "重新整理") }}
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
      t("尚未配置存储目标", "No storage targets configured", "尚未設定儲存目標")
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
  <article v-for="(item, i) in draft" :key="i" data-testid="target">
    <div class="row">
      <strong>{{ item.Name || t("未命名", "Unnamed", "未命名") }}</strong>
      <span class="badge">{{ strategyLabel(item.Strategy) }}</span>
      <span class="spacer"></span>
      <button class="plain" @click="draft.splice(i, 1)">
        {{ t("移除", "Remove", "移除") }}
      </button>
    </div>
    <div class="grid">
      <label
        >{{ t("名称", "Name", "名稱")
        }}<input
          v-model.trim="item.Name"
          pattern="[A-Za-z0-9_-]{1,64}"
          required
      /></label>
      <label
        >{{ t("策略", "Strategy", "策略")
        }}<select v-model="item.Strategy" @change="changed(item)">
          <option v-for="s in strategies" :key="s.value" :value="s.value">
            {{ s.label }}
          </option>
        </select></label
      >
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
      <label
        >{{
          t(
            "最低可用空间（字节）",
            "Minimum free space (bytes)",
            "最低可用空間（位元組）",
          )
        }}<input type="number" min="0" step="1" v-model.number="item.MinFree"
      /></label>
    </div>
    <p class="problem" v-for="issue in errors[i]" :key="issue">{{ issue }}</p>
  </article>
  <div class="row">
    <button :disabled="!canSave" @click="run(save)">
      {{ t("保存目标", "Save targets", "儲存目標設定") }}</button><small
      v-if="dirty"
      >{{ t("有未保存的更改", "Unsaved changes", "有未儲存的變更") }}</small
    >
  </div>
  <h3>{{ t("运行状态", "Live status", "執行狀態") }}</h3>
  <p v-if="!names.length">
    {{ t("暂无运行状态", "No live status", "暫無執行狀態") }}
  </p>
  <article v-for="name in names" :key="'status-' + name" data-testid="status">
    <div class="row">
      <strong>{{ name }}</strong>
      <span class="badge" v-if="target(name)">{{
        strategyLabel(target(name)?.Strategy || "")
      }}</span>
      <span
        class="badge"
        :class="status(name)?.Ready ? 'ok' : 'bad'"
        :aria-label="
          status(name)?.Ready
            ? t('就绪', 'Ready', '就緒')
            : t('不可用', 'Not ready', '不可用')
        "
        >{{
          status(name)?.Ready
            ? t("就绪", "Ready", "就緒")
            : t("不可用", "Not ready", "不可用")
        }}</span
      >
    </div>
    <p>
      {{ bytes(status(name)?.Free) }} / {{ bytes(status(name)?.Total) }} ·
      {{ status(name)?.Device || "—" }} · {{ status(name)?.FSType || "—" }}
    </p>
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
  <h3>{{ t("归档请求", "Archive requests", "歸檔請求") }}</h3>
  <p v-if="!requests.length">
    {{ t("暂无归档请求", "No archive requests", "暫無歸檔請求") }}
  </p>
  <article v-for="request in requests" :key="request.ID" data-testid="request">
    <div class="row">
      <strong>{{ request.ID }}</strong>
      <span class="badge">{{ request.Target }}</span>
      <span
        class="badge"
        :class="{
          ok: request.State === 'approved',
          bad: request.State === 'declined',
        }"
        >{{ requestLabel(request.State) }}</span
      >
    </div>
    <p>{{ request.Path }}</p>
    <p>
      {{ t("文件", "Files", "檔案") }} {{ request.Count }} ·
      {{ bytes(request.Bytes) }} ·
      {{ t("请求时可用", "Free at request", "請求時可用") }}
      {{ bytes(request.Free) }}
    </p>
    <div class="row" v-if="request.State === 'pending'">
      <button @click="run(() => decide('confirm', request.ID))">
        {{ t("批准", "Confirm", "批准") }}</button><button
        class="tonal"
        @click="run(() => decide('decline', request.ID))"
      >
        {{ t("拒绝", "Decline", "拒絕") }}
      </button>
    </div>
    <div class="row" v-else-if="request.State === 'declined'">
      <button class="tonal" @click="run(() => decide('retry', request.ID))">
        {{ t("重试", "Retry", "重試") }}
      </button>
    </div>
  </article>
  <h3>{{ t("文件", "Files", "檔案") }}</h3>
  <p v-if="progress">
    {{ t("正在归档", "Archiving", "正在歸檔") }} · {{ progress.Target }} ·
    {{ progress.Name }} · {{ bytes(progress.Copied) }} /
    {{ bytes(progress.Size) }}
  </p>
  <p v-if="!files.length">{{ t("暂无文件", "No files", "暫無檔案") }}</p>
  <article
    v-for="(file, i) in files"
    :key="file.Target + file.Name + i"
    data-testid="file"
  >
    <div class="row">
      <strong>{{ file.Name }}</strong>
      <span class="badge">{{ file.Target }}</span>
      <span class="badge">{{ text(file.State) }}</span>
    </div>
    <p>{{ bytes(file.Size) }} · {{ when(file.Updated) }}</p>
  </article>
</template>
