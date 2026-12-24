<script setup lang="ts">
import { ref, computed, watch, onMounted, onUnmounted } from "vue";
import {
  api,
  run,
  t,
  text,
  labels,
  isArchiveWait,
  taskErrorText,
  bytes,
  type Task,
  message,
  busy,
  confirmAction,
  requestAllArchives,
} from "./client";
import {
  ChevronDown,
  RefreshCw,
  Plus,
  ChevronLeft,
  ChevronRight,
  Archive,
  Trash2,
} from "lucide-vue-next";
import StatusBadge from "./StatusBadge.vue";
import ProgressBar from "./ProgressBar.vue";
import EmptyState from "./EmptyState.vue";
import SelectField from "./SelectField.vue";
const props = defineProps<{ tasks: Task[] }>();
const link = ref(""),
  filter = ref(""),
  page = ref(0),
  rows = ref<Task[]>([]),
  loaded = ref(false);
watch(
  () => props.tasks,
  (v) => {
    if (!filter.value && !page.value) {
      rows.value = v;
      loaded.value = true;
    }
  },
);
const details = ref<Record<string, Task>>({});
async function detail(id: string) {
  details.value[id] = await api("tasks/detail", { ID: id });
}
const shown = computed(() =>
  loaded.value || filter.value || page.value ? rows.value : props.tasks,
);
const actions: Record<string, string[]> = {
  CONFIRM: ["confirm", "cancel"],
  PAUSED: ["resume", "cancel"],
  FAILED: ["retry", "clean"],
  CANCELLED: ["retry", "clean"],
  STAGED: ["archive"],
  WAITING_FOR_VOLUME: ["archive"],
};
function options({ state, can_refuse, file_count, cleaned, cleaning, error }: Task) {
  if (cleaning) return [];
  if (state === "CANCELLED" && file_count) return [];
  if (cleaned && ["CANCELLED", "FAILED"].includes(state)) return ["retry"];
  if (error === "archive_held") return ["archive"];
  if (can_refuse) return ["archive", "refuse"];
  return (
    actions[state] ||
    (["QUEUED", "RESOLVING", "DOWNLOADING", "RETRY_WAIT"].includes(state)
      ? ["pause", "cancel"]
      : [])
  );
}
let requestID = 0,
  mounted = true;
async function load(index: number) {
  const request = ++requestID;
  const result = await api<Task[]>("tasks/list", {
    State: filter.value,
    Offset: index * 100,
  });
  if (!mounted || request !== requestID) return;
  rows.value = result || [];
  page.value = index;
  loaded.value = true;
}
let refreshTimer: ReturnType<typeof setInterval>;
onMounted(() => {
  refreshTimer = setInterval(async () => {
    if (busy.value || document.hidden) return;
    try {
      if (filter.value || page.value) await load(page.value);
    } catch {
      /* retain visible data */
    }
  }, 10000);
});
onUnmounted(() => {
  mounted = false;
  requestID++;
  clearInterval(refreshTimer);
});
interface StagePlan {
  Token: string;
  tasks: number;
  files: number;
  bytes: number;
  Skipped: number;
}
async function clearStage() {
  const p = await api<StagePlan>("tasks/clear_preview");
  const title = t("清空全部暂存", "Clear all staging", "清空全部暫存");
  const skipped = (n: number) => t(`跳过或失败 ${n} 个任务`, `Skipped or failed: ${n}`, `跳過或失敗 ${n} 個任務`);
  if (!p.tasks) {
    message.value = t("没有可清理的文件", "Nothing to clear", "沒有可清理的檔案") + " · " + skipped(p.Skipped);
    return;
  }
  const ok = await confirmAction(title, t(
    `永久删除所有用户的暂存文件？共 ${p.tasks} 个任务、${p.files} 个文件，合计 ${bytes(p.bytes)}。包括待确认、已拒绝和已取消的任务，跨越所有分页和筛选。正在传输、已批准的批次和归档目标不受影响。跳过 ${p.Skipped} 个任务。两分钟内有效。`,
    `Permanently delete staged files for all users? ${p.tasks} tasks, ${p.files} files, ${bytes(p.bytes)}. Includes waiting, refused and cancelled tasks across all filters and pages. Active transfers, approved batches and archive destinations are protected. Skipped: ${p.Skipped}. Expires in 2 minutes.`,
    `永久刪除所有使用者的暫存檔案？共 ${p.tasks} 個任務、${p.files} 個檔案，合計 ${bytes(p.bytes)}。包括待確認、已拒絕和已取消的任務，跨越所有分頁和篩選。正在傳輸、已批准的批次和歸檔目標不受影響。跳過 ${p.Skipped} 個任務。兩分鐘內有效。`,
  ));
  const result = await api<StagePlan>(ok ? "tasks/clear_confirm" : "tasks/clear_cancel", { ID: p.Token });
  if (!ok) return;
  message.value = t(
    `已清理 ${result.files} 个文件，释放 ${bytes(result.bytes)}`,
    `Cleared ${result.files} files, freed ${bytes(result.bytes)}`,
    `已清理 ${result.files} 個檔案，釋放 ${bytes(result.bytes)}`,
  ) + " · " + skipped(result.Skipped);
  details.value = {};
  await load(0);
}
async function archiveAll() {
  if (await requestAllArchives()) await load(page.value);
}
async function act(op: string, id = "") {
  if (
    op === "clean" &&
    !(await confirmAction(
      text(op),
      t(
        "清理此任务的暂存文件？",
        "Clean staged files for this task?",
        "清除此任務的暫存檔案？",
      ) +
        " · " +
        id,
    ))
  )
    return;
  await api("tasks/" + op, { ID: id, Value: link.value });
  if (op === "submit") link.value = "";
  message.value = op === "refuse"
    ? t("已拒绝归档，暂存文件已保留", "Archive refused. Staged files retained.", "已拒絕歸檔，暫存檔案已保留")
    : t("操作成功", "Done");
  await load(page.value);
  if (id) await detail(id);
}
</script>
<template>
  <form
    class="row task-submit"
    @submit.prevent="run(() => act('submit'), $event)"
  >
    <input
      required
      v-model.trim="link"
      aria-label="Telegram URL"
      placeholder="https://t.me/channel/123"
    />
    <button>
      <Plus aria-hidden="true" />{{ t("提交任务", "Add task", "提交任務") }}
    </button>
  </form>
  <div class="task-toolbar">
    <div class="row">
      <SelectField
        label="Filter"
        v-model="filter"
        :options="[
          { value: '', label: t('全部状态', 'All states', '全部狀態') },
          ...Object.keys(labels())
            .filter((k) => k === k.toUpperCase())
            .map((value) => ({ value, label: text(value) })),
        ]"
        @change="run(() => load(0))"
      />
      <button class="tonal" @click="run(() => load(page), $event)">
        <RefreshCw aria-hidden="true" />{{ t("刷新", "Refresh", "重新整理") }}
      </button>
      <button class="tonal" type="button" @click="run(archiveAll, $event)">
        <Archive aria-hidden="true" />{{
          t("全部归档", "Archive all", "全部歸檔")
        }}
      </button>
      <button class="danger" type="button" @click="run(clearStage, $event)">
        <Trash2 aria-hidden="true" />{{ t("清空全部暂存", "Clear all staging", "清空全部暫存") }}
      </button>
    </div>
    <small
      >{{ t("第", "Page", "第") }} {{ page + 1 }} · {{ shown?.length || 0 }}
      {{ t("项任务", "tasks", "項任務") }}</small
    >
  </div>
  <EmptyState
    v-if="!shown?.length"
    :title="t('暂无任务', 'No tasks yet', '暫無任務')"
    :description="
      t(
        '提交链接或更改筛选条件。',
        'Submit a link or change the filter.',
        '提交連結或變更篩選條件。',
      )
    "
  />
  <div v-else class="task-table">
    <div class="task-head" aria-hidden="true">
      <span>{{ t("来源", "Source", "來源") }}</span><span>{{
        t("状态", "Status", "狀態")
      }}</span
      ><span>{{ t("进度 / 大小", "Progress / size", "進度 / 大小") }}</span
      ><span class="task-rate">{{ t("速度", "Speed", "速度") }}</span
      ><span></span>
    </div>
    <details
      v-for="j in shown"
      :key="j.id"
      class="task-entry"
      @toggle="
        ($event.target as HTMLDetailsElement).open &&
        run(() => detail(j.id), $event)
      "
    >
      <summary class="task-summary">
        <div>
          <strong>{{ j.source.peer }}</strong><small
            >#{{ j.source.first }} · {{ j.backend }}</small
          ><small
            v-if="j.error"
            :class="{ problem: !isArchiveWait(j.error) }"
            >{{ taskErrorText(j.error) }}</small
          >
        </div>
        <StatusBadge :state="j.state" :task-error="j.error" />
        <div class="task-progress">
          <small>{{ bytes(j.bytes) }} / {{ bytes(j.total) }}</small
          ><ProgressBar
            :value="j.bytes"
            :max="j.total"
            :label="t('下载进度', 'Download progress', '下載進度')"
          />
        </div>
        <span class="task-rate">{{ bytes(j.speed) }}/s</span>
        <ChevronDown class="task-chevron" aria-hidden="true" />
      </summary>
      <div class="task-detail">
        <small
          >{{ j.id }} · ID {{ j.user }} · {{ text("retry") }} ×
          {{ j.attempts }}</small
        >
        <p v-if="j.error" :role="isArchiveWait(j.error) ? undefined : 'alert'">
          {{ taskErrorText(j.error) }}
        </p>
        <div v-for="f in details[j.id]?.files" :key="f.name" class="data-row">
          <div>
            <strong>{{ f.name }}</strong><small>{{ bytes(f.size) }}</small>
          </div>
          <StatusBadge :state="f.archived ? 'COMPLETED' : 'STAGED'">{{
            f.cleaned
              ? t("已清理", "Cleaned", "已清理")
              : f.archived
                ? text("COMPLETED")
                : text("STAGED")
          }}</StatusBadge>
        </div>
        <div class="row">
          <button
            v-for="op in options(j)"
            :key="op"
            :class="['cancel', 'clean', 'refuse'].includes(op) ? 'danger' : 'tonal'"
            @click="run(() => act(op, j.id), $event)"
          >
            {{ text(op) }}
          </button>
        </div>
      </div>
    </details>
  </div>
  <div class="row">
    <button
      class="outlined"
      :disabled="page === 0"
      @click="run(() => load(page - 1), $event)"
    >
      <ChevronLeft aria-hidden="true" />{{ t("上一页", "Previous", "上一頁") }}
    </button>
    <span class="spacer"></span>
    <button
      class="outlined"
      :disabled="shown?.length !== 100"
      @click="run(() => load(page + 1), $event)"
    >
      {{ t("下一页", "Next", "下一頁") }}<ChevronRight aria-hidden="true" />
    </button>
  </div>
</template>
