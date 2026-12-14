<script setup lang="ts">
import { computed, ref, onMounted, onUnmounted } from "vue";
import {
  Download,
  Activity,
  Archive,
  ListChecks,
  HardDrive,
  Globe,
  Smartphone,
  Bot,
  Terminal,
  ArrowUpRight,
} from "lucide-vue-next";
import {
  t,
  api,
  type Totals,
  type LogPage,
  type LogEvent,
  text,
  bytes,
  strategyLabel,
  isArchiveWait,
  taskErrorText,
  type Settings,
  type Snapshot,
  type LoginView,
} from "./client";
import { formatTotal } from "./capacity";
import { logMessage } from "./log-labels";
import MetricCard from "./MetricCard.vue";
import ProgressBar from "./ProgressBar.vue";
import StatusBadge from "./StatusBadge.vue";
import EmptyState from "./EmptyState.vue";
const props = defineProps<{
  live: Snapshot;
  settings: Settings;
  serviceText: string;
  serviceEnabled: boolean;
  steps: string[];
}>();
const totals = ref<Totals>();
const recentEvents = ref<LogEvent[]>([]);
let timer: ReturnType<typeof setInterval>,
  activePage = true,
  reading = false;
async function refreshOverview() {
  if (reading || document.hidden) return;
  reading = true;
  try {
    const v = await api<Totals>("totals");
    if (activePage) totals.value = v;
  } catch {
    // Keep the last known totals on transient refresh errors. An initial failure remains unknown.
  }
  try {
    const v = await api<LogPage>("logs", { Log: { Limit: 5 } });
    if (activePage) recentEvents.value = v.Entries.reverse();
  } catch {
    /* temporary failure: retain previous safe events */
  } finally {
    reading = false;
  }
}
onMounted(() => {
  void refreshOverview();
  timer = setInterval(refreshOverview, 30000);
});
onUnmounted(() => {
  activePage = false;
  clearInterval(timer);
});
const emit = defineEmits<{ navigate: [page: number] }>();
const navigate = (page: number) => emit("navigate", page);
const login = computed<LoginView>(() => props.live.Login || {});
const tasks = computed(() => props.live.Tasks || []);
const active = computed(() =>
  tasks.value.filter((j) => ["DOWNLOADING", "RESOLVING"].includes(j.state)),
);
const errors = computed(() =>
  tasks.value.filter((v) => v.error && !isArchiveWait(v.error)),
);
const approvalCount = computed(
  () =>
    props.live.Storage?.Requests?.filter((r) => r.State === "pending").length ??
    "—",
);
const metrics = computed(
  () =>
    [
      [
        Download,
        t("下载速度", "Download rate", "下載速度"),
        props.live.Speed == null ? "—" : bytes(props.live.Speed) + "/s",
      ],
      [
        Activity,
        t("活动任务", "Active tasks", "活動任務"),
        props.live.Running ?? "—",
      ],
      [
        Archive,
        t("等待归档", "Awaiting archive", "等待歸檔"),
        props.live.Waiting ?? "—",
      ],
      [
        ListChecks,
        t("待审批归档", "Archive approvals", "待審批歸檔"),
        approvalCount.value,
      ],
    ] as const,
);
</script>
<template>
  <section class="dashboard">
    <div class="dashboard-hero">
      <h2>{{ t("实时活动", "Live activity", "即時活動") }}</h2>
      <div class="dashboard-service">
        <StatusBadge
          :tone="
            !serviceEnabled ? 'neutral' : live.Online ? 'success' : 'warning'
          "
          >{{ serviceText }}</StatusBadge
        >
        <small>{{ live.Bot || "Telegram Bot" }}</small>
        <button class="plain" @click="navigate(10)">
          {{ steps[10] }}<ArrowUpRight aria-hidden="true" />
        </button>
      </div>
    </div>
    <div class="metric-grid">
      <MetricCard
        v-for="([icon, name, value], i) in metrics"
        :key="name"
        :icon="icon"
        :label="name"
        :value="value"
        :featured="i === 0"
      />
    </div>
    <section class="usage-section">
      <div class="section-heading">
        <h2>{{ t("累计使用", "Lifetime usage", "累計使用") }}</h2>
        <p>
          {{
            t(
              "根据已验证的历史文件记录计算。",
              "Calculated from verified historical file records.",
              "根據已驗證的歷史檔案記錄計算。",
            )
          }}
        </p>
      </div>
      <div class="usage-grid">
        <article class="usage-metric">
          <span class="usage-icon"><Download aria-hidden="true" /></span>
          <div>
            <small>{{ t("累计下载", "Downloaded", "累計下載") }}</small>
            <div class="metric-value">
              {{ formatTotal(totals?.DownloadBytes) }}
            </div>
          </div>
          <div class="usage-count">
            <strong>{{ totals?.DownloadFiles ?? "—" }}</strong><small>{{
              t("个文件", "files", "個檔案")
            }}</small>
          </div>
        </article>
        <article class="usage-metric">
          <span class="usage-icon"><Archive aria-hidden="true" /></span>
          <div>
            <small>{{ t("累计归档", "Archived", "累計歸檔") }}</small>
            <div class="metric-value">
              {{ formatTotal(totals?.ArchiveBytes) }}
            </div>
          </div>
          <div class="usage-count">
            <strong>{{ totals?.ArchiveFiles ?? "—" }}</strong><small>{{
              t("个文件", "files", "個檔案")
            }}</small>
          </div>
        </article>
      </div>
    </section>
    <div class="dashboard-columns">
      <section class="panel dashboard-storage">
        <div class="row">
          <h2>{{ steps[7] }}</h2>
          <span class="spacer"></span
          ><button
            class="plain icon-button"
            :aria-label="steps[7]"
            :title="steps[7]"
            @click="navigate(7)"
          >
            <HardDrive aria-hidden="true" />
          </button>
        </div>
        <strong class="metric-value"
          >{{ bytes(live.Bytes) }} / {{ bytes(settings.MaxBytes) }}</strong
        >
        <ProgressBar
          :value="live.Bytes"
          :max="settings.MaxBytes"
          :label="steps[7]"
        />
        <p class="storage-summary">
          {{ live.Files ?? "—" }} {{ t("个文件", "files", "個檔案") }} ·
          {{ bytes(live.Free) }} {{ t("可用", "free", "可用") }}
        </p>
        <article v-if="live.ArchiveProgress" class="archive-live">
          <div class="row">
            <strong>{{ live.ArchiveProgress.Name }}</strong><small>{{
              live.ArchiveProgress.Target
            }}</small>
          </div>
          <ProgressBar
            :value="live.ArchiveProgress.Copied"
            :max="live.ArchiveProgress.Size"
            :label="t('归档进度', 'Archive progress', '歸檔進度')"
          />
        </article>
        <div class="row">
          <h3>{{ steps[8] }}</h3>
          <span class="spacer"></span
          ><button class="plain" @click="navigate(8)">
            {{ t("管理", "Manage", "管理") }}
          </button>
        </div>
        <div class="data-list" v-if="live.Storage?.Targets?.length">
          <div class="data-row" v-for="b in live.Storage.Targets" :key="b.Name">
            <div>
              <strong>{{ b.Name }}</strong><small
                >{{ strategyLabel(b.Strategy) }} ·
                {{ bytes(live.Storage.Status?.[b.Name]?.Free) }} /
                {{ bytes(live.Storage.Status?.[b.Name]?.Total) }}</small
              >
            </div>
            <StatusBadge
              :tone="
                live.Storage.Status?.[b.Name]?.Ready ? 'success' : 'neutral'
              "
              >{{
                live.Storage.Status?.[b.Name]?.Ready
                  ? t("就绪", "Ready", "就緒")
                  : live.Storage.Status?.[b.Name]
                    ? t("不可用", "Not ready", "不可用")
                    : "—"
              }}</StatusBadge
            >
          </div>
        </div>
        <EmptyState
          v-else
          :title="t('暂无存储状态', 'No storage status', '暫無儲存狀態')"
        />
      </section>
      <section class="panel dashboard-connections">
        <h2>{{ t("连接状态", "Connections", "連線狀態") }}</h2>
        <div class="data-list">
          <div class="data-row">
            <Globe aria-hidden="true" />
            <div>
              <strong>v2rayN {{ live.Proxy?.Version || "" }}</strong
              ><small>{{ live.Proxy?.Node || "—" }}</small>
            </div>
            <StatusBadge
              :tone="
                live.Proxy?.Healthy
                  ? 'success'
                  : live.Proxy
                    ? 'error'
                    : 'neutral'
              "
              >{{
                live.Proxy?.Healthy
                  ? t("健康", "Healthy", "健康")
                  : live.Proxy
                    ? text("offline")
                    : "—"
              }}</StatusBadge
            >
          </div>
          <div class="data-row">
            <Smartphone aria-hidden="true" />
            <div>
              <strong>Telegram</strong
              ><small>{{
                login.Account?.Username || login.Account?.ID || "—"
              }}</small>
            </div>
            <StatusBadge :state="login.State">{{
              text(login.State) || "—"
            }}</StatusBadge>
          </div>
          <div class="data-row">
            <Bot aria-hidden="true" />
            <div>
              <strong>Telegram Bot</strong><small>{{ live.Bot || "—" }}</small>
            </div>
            <StatusBadge :tone="live.Online ? 'success' : 'neutral'">{{
              live.Online
                ? t("在线", "Online", "上線")
                : live.Online === false
                  ? text("offline")
                  : "—"
            }}</StatusBadge>
          </div>
          <div class="data-row">
            <Terminal aria-hidden="true" /><strong>tdl</strong
            ><span>{{ live.TDL || "—" }}</span>
          </div>
        </div>
      </section>
      <section class="panel dashboard-downloads">
        <div class="row">
          <h2>{{ t("活动下载", "Active downloads", "活動下載") }}</h2>
          <span class="spacer"></span
          ><button class="plain" @click="navigate(11)">
            {{ t("所有任务", "All tasks", "所有任務") }}
          </button>
        </div>
        <EmptyState
          v-if="!active.length"
          :title="t('暂无活动下载', 'No active downloads', '暫無活動下載')"
        />
        <article v-for="j in active" :key="j.id">
          <div class="row">
            <strong>{{ j.source.peer }}</strong><StatusBadge
              :state="j.state"
              :task-error="j.error"
            />
          </div>
          <ProgressBar
            :value="j.bytes"
            :max="j.total"
            :label="j.source.peer"
          /><small>{{ bytes(j.bytes) }} / {{ bytes(j.total) }}</small>
        </article>
      </section>
      <section class="panel dashboard-errors">
        <h2>{{ t("最近错误", "Recent errors", "最近錯誤") }}</h2>
        <EmptyState
          v-if="!live.Error && !errors.length"
          :title="t('暂无错误记录', 'No reported errors', '暫無錯誤記錄')"
        />
        <p v-if="live.Error" class="problem">{{ text(live.Error) }}</p>
        <article v-for="j in errors.slice(0, 5)" :key="j.id">
          <strong>{{ j.source.peer }}</strong>
          <p class="problem">{{ taskErrorText(j.error) }}</p>
        </article>
      </section>
      <section class="panel dashboard-events">
        <div class="row">
          <h2>{{ t("最近事件", "Recent events", "最近事件") }}</h2>
          <span class="spacer" /><button class="plain" @click="navigate(12)">
            {{ t("系统日志", "System logs", "系統日誌") }}
          </button>
        </div>
        <EmptyState
          v-if="!recentEvents.length"
          :title="t('暂无事件', 'No events available', '暫無事件')"
        />
        <div
          v-for="e in recentEvents"
          :key="e.ID"
          class="data-row dashboard-event"
        >
          <strong>{{ logMessage(e) }}</strong>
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
        </div>
      </section>
    </div>
  </section>
</template>
