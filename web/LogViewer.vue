<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted, nextTick } from "vue";
import {
  Copy,
  Download,
  Pause,
  Play,
  RefreshCw,
  ArrowDownToLine,
} from "lucide-vue-next";
import { api, t, text, message, type LogEvent, type LogPage } from "./client";
import { modules, logMessage } from "./log-labels";
import StatusBadge from "./StatusBadge.vue";
import EmptyState from "./EmptyState.vue";
import SelectField from "./SelectField.vue";
const entries = ref<LogEvent[]>([]),
  level = ref(""),
  module = ref(""),
  search = ref(""),
  since = ref(""),
  until = ref("");
const follow = ref(true),
  pending = ref(false),
  loaded = ref(false),
  more = ref(false),
  problem = ref(""),
  newest = ref(0),
  cursor = ref(0);
const scroller = ref<HTMLElement>();
let mounted = true,
  timer: ReturnType<typeof setInterval>,
  serial = 0;
const moduleNames = computed(modules);
const filter = () => ({
  Level: level.value,
  Module: module.value,
  Search: search.value.trim(),
  Since: since.value ? new Date(since.value).toISOString() : "",
  Until: until.value ? new Date(until.value).toISOString() : "",
  Limit: 100,
});
let applied = filter();
const nearBottom = () =>
  !scroller.value ||
  scroller.value.scrollHeight -
    scroller.value.scrollTop -
    scroller.value.clientHeight <
    30;
async function bottom() {
  await nextTick();
  if (scroller.value) scroller.value.scrollTop = scroller.value.scrollHeight;
  newest.value = 0;
}
async function fetchPage(kind: "reset" | "older" | "increment") {
  if (!mounted || (pending.value && kind !== "reset")) return;
  const request = ++serial;
  pending.value = true;
  try {
    if (kind === "reset") applied = filter();
    const result = await api<LogPage>("logs", {
      Log: {
        ...applied,
        Before: kind === "older" ? entries.value[0]?.ID : undefined,
        After: kind === "increment" ? cursor.value : undefined,
      },
    });
    if (!mounted || request !== serial) return;
    if (kind === "reset") {
      entries.value = result.Entries;
      cursor.value = result.Cursor;
      more.value = result.More;
      loaded.value = true;
      await bottom();
    } else if (kind === "older") {
      const area = scroller.value,
        height = area?.scrollHeight || 0,
        top = area?.scrollTop || 0;
      entries.value = [...result.Entries, ...entries.value].slice(0, 500);
      more.value = result.More;
      // Pause following while browsing history. Preserve the visible content.
      follow.value = false;
      await nextTick();
      if (area) area.scrollTop = top + area.scrollHeight - height;
    } else {
      const atBottom = nearBottom();
      const fresh = result.Entries.filter(
        (e) => !entries.value.some((old) => old.ID === e.ID),
      );
      // Do not truncate a history page under the reader. Pause and indicate new events.
      if (
        !atBottom ||
        (entries.value.length + fresh.length > 500 && !follow.value)
      ) {
        newest.value += fresh.length;
        follow.value = false;
        return;
      }
      entries.value = [...entries.value, ...fresh].slice(-500);
      cursor.value = result.Cursor;
      if (atBottom && follow.value) await bottom();
    }
    problem.value = "";
  } catch (e) {
    if (mounted && serial === request) problem.value = (e as Error).message;
  } finally {
    if (mounted && serial === request) pending.value = false;
  }
}
async function latest() {
  follow.value = true;
  await fetchPage("reset");
}
async function toggle() {
  follow.value = !follow.value;
  if (follow.value) {
    await fetchPage("reset");
  }
}
async function copy(e: LogEvent) {
  try {
    await navigator.clipboard.writeText(JSON.stringify(e));
    message.value = t("已复制", "Copied", "已複製");
  } catch {
    problem.value = t(
      "无法访问剪贴板",
      "Clipboard unavailable",
      "無法存取剪貼簿",
    );
  }
}
async function exportLogs() {
  if (pending.value) return;
  pending.value = true;
  try {
    const data = await api<LogPage>("logs/export", { Log: applied });
    const file = new Blob(
      [data.Entries.map((e) => JSON.stringify(e)).join("\n") + "\n"],
      { type: "application/x-ndjson" },
    );
    const url = URL.createObjectURL(file),
      a = document.createElement("a");
    a.href = url;
    a.download = "televault-events.jsonl";
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (e) {
    problem.value = (e as Error).message;
  } finally {
    pending.value = false;
  }
}
onMounted(() => {
  void fetchPage("reset");
  timer = setInterval(() => {
    if (follow.value && !document.hidden) void fetchPage("increment");
  }, 3000);
});
onUnmounted(() => {
  mounted = false;
  clearInterval(timer);
  serial++;
});
</script>
<template>
  <section class="panel log-viewer">
    <div class="row">
      <div>
        <h2>{{ t("运行事件", "Service events", "執行事件") }}</h2>
        <p>
          {{
            t(
              "本地持久化 · 最近约 10 MiB",
              "Local persistence · latest ~10 MiB",
              "本機持久化 · 最近約 10 MiB",
            )
          }}
        </p>
      </div>
      <span class="spacer" /><StatusBadge
        :tone="follow ? 'success' : 'neutral'"
        >{{
          follow
            ? t("实时跟踪", "Live", "即時追蹤")
            : t("已暂停", "Paused", "已暫停")
        }}</StatusBadge
      >
    </div>
    <form @submit.prevent="fetchPage('reset')" class="log-filters">
      <label
        >{{ t("级别", "Level", "等級")
        }}<SelectField
          v-model="level"
          :label="t('级别', 'Level', '等級')"
          :options="[
            { value: '', label: t('全部', 'All', '全部') },
            ...['INFO', 'WARN', 'ERROR'].map((value) => ({
              value,
              label: value,
            })),
          ]"
      /></label>
      <label
        >{{ t("模块", "Module", "模組")
        }}<SelectField
          v-model="module"
          :label="t('模块', 'Module', '模組')"
          :options="[
            { value: '', label: t('全部', 'All', '全部') },
            ...Object.entries(moduleNames).map(([value, label]) => ({
              value,
              label,
            })),
          ]"
      /></label>
      <label
        >{{ t("开始时间", "From", "開始時間")
        }}<input
          :aria-label="t('开始时间', 'From', '開始時間')"
          type="datetime-local"
          v-model="since"
      /></label>
      <label
        >{{ t("结束时间", "To", "結束時間")
        }}<input
          :aria-label="t('结束时间', 'To', '結束時間')"
          type="datetime-local"
          v-model="until"
      /></label>
      <label class="log-search"
        >{{
          t(
            "关键词（事件码 / 英文 / 任务 ID）",
            "Search event, English text or task ID",
            "關鍵字（事件碼 / 英文 / 任務 ID）",
          )
        }}<input type="search" v-model="search" maxlength="256"
      /></label>
      <button :disabled="pending">
        {{ t("应用筛选", "Apply filters", "套用篩選") }}
      </button>
    </form>
    <div class="row log-toolbar">
      <button class="tonal" :disabled="pending" @click="fetchPage('reset')">
        <RefreshCw aria-hidden="true" />{{ t("刷新", "Refresh", "重新整理") }}
      </button>
      <button class="tonal" @click="toggle">
        <component :is="follow ? Pause : Play" aria-hidden="true" />{{
          follow
            ? t("暂停跟踪", "Pause live", "暫停追蹤")
            : t("恢复跟踪", "Resume live", "恢復追蹤")
        }}
      </button>
      <button class="outlined" :disabled="pending" @click="exportLogs">
        <Download aria-hidden="true" />{{
          t("导出 JSONL", "Export JSONL", "匯出 JSONL")
        }}
      </button>
      <span class="spacer" /><button class="plain" @click="latest">
        <ArrowDownToLine aria-hidden="true" />{{ t("最新", "Latest", "最新") }}
      </button>
    </div>
    <p v-if="problem" role="alert" class="problem">{{ text(problem) }}</p>
    <button
      v-if="more"
      class="outlined"
      :disabled="pending"
      @click="fetchPage('older')"
    >
      {{ t("加载更早记录", "Load older events", "載入較早記錄") }}
    </button>
    <div
      class="log-scroll"
      ref="scroller"
      tabindex="0"
      :aria-label="t('事件记录', 'Event records', '事件記錄')"
    >
      <div v-if="!loaded" class="log-skeleton" aria-busy="true">
        {{ t("正在读取日志…", "Reading events…", "正在讀取日誌…") }}
      </div>
      <EmptyState
        v-else-if="!entries.length"
        :title="t('暂无匹配事件', 'No matching events', '暫無符合事件')"
      />
      <div v-for="e in entries" :key="e.ID" class="log-entry">
        <time :datetime="e.Timestamp">{{
          new Date(e.Timestamp).toLocaleString()
        }}</time>
        <StatusBadge
          :tone="
            e.Level === 'ERROR'
              ? 'error'
              : e.Level === 'WARN'
                ? 'warning'
                : 'neutral'
          "
          >{{ e.Level }}</StatusBadge
        >
        <small>{{
          moduleNames[e.Module as keyof typeof moduleNames] || e.Module
        }}</small>
        <div>
          <strong>{{ logMessage(e) }}</strong><small
            v-if="e.TaskID"
            class="log-task"
            >{{ e.TaskID }}</small
          >
        </div>
        <button
          class="plain icon-button"
          :aria-label="t('复制日志', 'Copy event', '複製日誌')"
          @click="copy(e)"
        >
          <Copy aria-hidden="true" />
        </button>
      </div>
    </div>
    <p v-if="newest" role="status">
      {{
        t(
          "有新事件，恢复实时跟踪以查看。",
          "New events available. Resume live to view them.",
          "有新事件，恢復即時追蹤以檢視。",
        )
      }}
    </p>
    <small>{{ entries.length }} {{ t("条事件", "events", "筆事件") }}</small>
  </section>
</template>
