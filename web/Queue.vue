<script setup lang="ts">
import { ref, computed, watch } from "vue";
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
  confirmAction,
} from "./client";
import {
  ChevronDown,
  RefreshCw,
  Plus,
  ChevronLeft,
  ChevronRight,
  Archive,
} from "lucide-vue-next";
import StatusBadge from "./StatusBadge.vue";
import ProgressBar from "./ProgressBar.vue";
import EmptyState from "./EmptyState.vue";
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
function options(state: string) {
  return (
    actions[state] ||
    (["QUEUED", "RESOLVING", "DOWNLOADING", "RETRY_WAIT"].includes(state)
      ? ["pause", "cancel"]
      : [])
  );
}
async function load(index: number) {
  rows.value = await api("tasks/list", {
    State: filter.value,
    Offset: index * 100,
  });
  page.value = index;
  loaded.value = true;
}
async function archiveAll() {
  const title = t("全部归档", "Archive all", "全部歸檔");
  if (
    !(await confirmAction(
      title,
      t(
        "请求所有已暂存任务归档（不限当前筛选和分页）。需要确认的挂载仍需主人批准，可在 Telegram 或存储目标页确认。",
        "Request archiving for all staged tasks, across all filters and pages. Mounts that require confirmation still need approval in Telegram or Storage targets.",
        "請求所有已暫存任務歸檔（不限目前篩選和分頁）。需要確認的掛載仍需擁有者批准，可在 Telegram 或儲存目標頁確認。",
      ),
    ))
  )
    return;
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
  await load(page.value);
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
  message.value = t("操作成功", "Done");
  await load(page.value);
  if (id) await detail(id);
}
</script>
<template>
  <form class="row" @submit.prevent="run(() => act('submit'))">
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
      <select aria-label="Filter" v-model="filter" @change="run(() => load(0))">
        <option value="">{{ t("全部状态", "All states", "全部狀態") }}</option>
        <option
          v-for="s in Object.keys(labels()).filter(
            (k) => k === k.toUpperCase(),
          )"
          :key="s"
          :value="s"
        >
          {{ text(s) }}
        </option>
      </select>
      <button class="tonal" @click="run(() => load(page))">
        <RefreshCw aria-hidden="true" />{{ t("刷新", "Refresh", "重新整理") }}
      </button>
      <button class="tonal" type="button" @click="run(archiveAll)">
        <Archive aria-hidden="true" />{{
          t("全部归档", "Archive all", "全部歸檔")
        }}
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
        ($event.target as HTMLDetailsElement).open && run(() => detail(j.id))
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
            v-for="op in options(j.state)"
            :key="op"
            :class="['cancel', 'clean'].includes(op) ? 'danger' : 'tonal'"
            @click="run(() => act(op, j.id))"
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
      @click="run(() => load(page - 1))"
    >
      <ChevronLeft aria-hidden="true" />{{ t("上一页", "Previous", "上一頁") }}
    </button>
    <span class="spacer"></span>
    <button
      class="outlined"
      :disabled="shown?.length !== 100"
      @click="run(() => load(page + 1))"
    >
      {{ t("下一页", "Next", "下一頁") }}<ChevronRight aria-hidden="true" />
    </button>
  </div>
</template>
