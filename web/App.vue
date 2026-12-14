<script setup lang="ts">
import { ref, computed, watch, onMounted } from "vue";
import {
  Vault,
  LayoutDashboard,
  ListChecks,
  Settings2,
  HardDrive,
  Globe,
  Activity,
  Download,
  Archive,
  RefreshCw,
  AlertCircle,
  LoaderCircle,
  ShieldCheck,
  Smartphone,
  Bot,
  Server,
  FileText,
  Info,
} from "lucide-vue-next";
import {
  api,
  run,
  lang,
  csrf,
  t,
  text,
  bytes,
  message,
  failure,
  busy,
  confirmAction,
  type Settings,
  type Task,
  type LoginView,
  type Snapshot,
  type ConfigView,
  type ProxyNode,
} from "./client";
import Storage from "./Storage.vue";
import Queue from "./Queue.vue";
import AppShell from "./AppShell.vue";
import PageHeader from "./PageHeader.vue";
import StatusBadge from "./StatusBadge.vue";
import Dashboard from "./Dashboard.vue";
import ProgressBar from "./ProgressBar.vue";
import EmptyState from "./EmptyState.vue";
import ConfirmDialog from "./ConfirmDialog.vue";
import FormField from "./FormField.vue";
import CapacityField from "./CapacityField.vue";
import SelectField from "./SelectField.vue";
import Feedback from "./Feedback.vue";
import LogViewer from "./LogViewer.vue";
import About from "./About.vue";
import ConfigActions from "./ConfigActions.vue";
const create = ref(false),
  loaded = ref(false),
  pass = ref(""),
  setupToken = ref(""),
  page = ref(2),
  settings = ref<Settings>(),
  view = ref<Partial<ConfigView>>({}),
  live = ref<Snapshot>({}),
  users = ref(""),
  subscription = ref(""),
  nodes = ref<ProxyNode[]>([]),
  nodeSearch = ref(""),
  answer = ref(""),
  checks = ref<Record<string, boolean>>({});
const visibleNodes = computed(() => {
  const query = nodeSearch.value.trim().toLocaleLowerCase();
  return query
    ? nodes.value.filter((node) =>
        (node.Name || node.ID).toLocaleLowerCase().includes(query),
      )
    : nodes.value;
});
const steps = computed(() => [
  t("概览", "Overview", "概覽"),
  t("创建管理员", "Create administrator", "建立管理員"),
  t("连接 v2rayN", "Connect v2rayN", "連接 v2rayN"),
  t("代理节点", "Proxy nodes", "代理節點"),
  t("Telegram 主账号", "Telegram account", "Telegram 主帳號"),
  "Telegram Bot",
  t("授权用户", "Authorized users", "授權使用者"),
  t("暂存空间", "Staging", "暫存空間"),
  t("存储目标", "Storage targets", "儲存目標"),
  t("环境检查", "Environment checks", "環境檢查"),
  t("服务管理", "Services", "服務管理"),
  t("下载任务", "Tasks", "下載任務"),
  t("系统日志", "System logs", "系統日誌"),
  t("关于 TeleVault", "About TeleVault", "關於 TeleVault"),
]);
const groups = computed(() => [
  { name: t("工作台", "Workspace", "工作台"), pages: [0, 11, 8] },
  { name: t("连接", "Connections", "連線"), pages: [2, 3, 4, 5] },
  { name: t("设置", "Settings", "設定"), pages: [6, 7] },
  { name: t("运维", "Operations", "維運"), pages: [9, 10, 12, 13] },
]);
const icons = [
  LayoutDashboard,
  Settings2,
  Settings2,
  Globe,
  Smartphone,
  Bot,
  ShieldCheck,
  HardDrive,
  Archive,
  ListChecks,
  Activity,
  Download,
  FileText,
  Info,
];
const login = computed<LoginView>(() => live.value.Login || {}),
  tasks = computed<Task[]>(() => live.value.Tasks || []);
const promptName = computed(() =>
  login.value.Prompt === "phone"
    ? t("手机号（含国家代码）", "Phone with country code", "手機號碼（含國碼）")
    : login.value.Prompt === "code"
      ? t("验证码", "Verification code", "驗證碼")
      : t("两步验证密码", "Two-step verification", "兩步驗證密碼"),
);
const configured = computed(() =>
  t("已配置，留空保留", "Configured · leave blank to keep", "已設定，留空保留"),
);
// Step is the server's durable setup cursor. A successful start writes 10;
// daily saves preserve that cursor, including while the scheduler is stopped.
const setup = computed(
  () => !!settings.value && !view.value.Enabled && settings.value.Step < 10,
);
const descriptions = computed(() => [
  t(
    "实时掌握下载、连接和归档状态。",
    "Monitor downloads, connections and archives in real time.",
    "即時掌握下載、連線與歸檔狀態。",
  ),
  "",
  t(
    "配置独立的代理 WebAPI 和 SOCKS5 连接。",
    "Configure the dedicated proxy WebAPI and SOCKS5 endpoint.",
    "設定獨立的代理 WebAPI 與 SOCKS5 連線。",
  ),
  t(
    "管理订阅、测试连接并选择生效节点。",
    "Manage subscriptions, test connectivity and select a node.",
    "管理訂閱、測試連線並選擇生效節點。",
  ),
  t(
    "管理下载使用的 Telegram 本地会话。",
    "Manage the local Telegram session used for downloads.",
    "管理下載使用的 Telegram 本機工作階段。",
  ),
  t(
    "配置用于接收任务与归档审批的 Bot。",
    "Configure the bot for tasks and archive approvals.",
    "設定用於接收任務與歸檔審批的 Bot。",
  ),
  t(
    "指定能够提交下载和操作任务的用户。",
    "Manage users authorized to submit and control tasks.",
    "指定能夠提交下載與操作任務的使用者。",
  ),
  t(
    "管理临时文件容量、保留空间及下载并发。",
    "Manage temporary capacity, reserved space and concurrency.",
    "管理暫存檔案容量、保留空間與下載並行數。",
  ),
  t(
    "配置归档目标，检查挂载并处理归档审批。",
    "Configure archive destinations, inspect mounts and approve archive requests.",
    "設定歸檔目標、檢查掛載與處理歸檔審批。",
  ),
  t(
    "验证服务依赖及存储环境。",
    "Validate service dependencies and storage environment.",
    "驗證服務相依項目與儲存環境。",
  ),
  t(
    "管理 Bot 和下载调度器的运行状态。",
    "Manage the bot and download scheduler.",
    "管理 Bot 與下載排程器的執行狀態。",
  ),
  t(
    "提交 Telegram 链接并管理下载生命周期。",
    "Submit Telegram links and manage the download lifecycle.",
    "提交 Telegram 連結與管理下載生命週期。",
  ),
  t(
    "查看持久化安全事件并排查故障。",
    "Inspect persistent service events and diagnose issues.",
    "檢視持久化安全事件與排查故障。",
  ),
  t(
    "查看应用版本、构建信息及开源许可证。",
    "View the application version, build information and open source licenses.",
    "查看應用程式版本、建置資訊及開放原始碼授權。",
  ),
]);
const serviceText = computed(() =>
  !view.value.Enabled
    ? t("已停止", "Stopped", "已停止")
    : live.value.Online
      ? t("在线", "Online", "上線")
      : live.value.Online === false
        ? t("正在等待连接", "Waiting for connection", "正在等待連線")
        : t("正在检查", "Checking", "正在檢查"),
);
let stream: EventSource | undefined;
watch(
  lang,
  (v) => {
    document.documentElement.lang = v;
    localStorage.setItem("language", v);
  },
  { immediate: true },
);
watch(csrf, (v) => {
  if (!v) {
    stream?.close();
    settings.value = undefined;
    live.value = {};
    nodes.value = [];
    nodeSearch.value = "";
    answer.value = "";
    subscription.value = "";
    checks.value = {};
  }
});
function navigate(n: number) {
  if (page.value === n) return;
  page.value = n;
  message.value = "";
  failure.value = "";
  window.scrollTo(0, 0);
}
function read(res: ConfigView) {
  view.value = res;
  settings.value = res.Settings;
  users.value = (res.Settings.Users || []).join(", ");
}
async function open() {
  read(await api<ConfigView>("config"));
  navigate(view.value.Enabled ? 0 : settings.value!.Step);
  stream?.close();
  stream = new EventSource("/api/events");
  stream.onmessage = (e) => (live.value = JSON.parse(e.data));
  stream.onerror = async () => {
    try {
      if (!(await api("session")).CSRF) csrf.value = "";
    } catch {
      // EventSource retries automatically when the server is temporarily unreachable.
    }
  };
}
onMounted(() =>
  run(async () => {
    const s = await api("session");
    create.value = s.Create;
    loaded.value = true;
    csrf.value = s.CSRF;
    if (csrf.value) await open();
  }),
);
async function signIn() {
  const v = pass.value;
  pass.value = "";
  const token = setupToken.value;
  setupToken.value = "";
  csrf.value = (
    await api("login", { Password: v, Create: create.value, SetupToken: token })
  ).CSRF;
  create.value = false;
  await open();
}
const saving = ref(false);
async function save(
  step = setup.value ? page.value : settings.value!.Step,
  rollback = false,
) {
  if (saving.value) return;
  const p = settings.value!;
  // JSON numbers outside the safe integer range cannot be round-tripped exactly.
  if (
    !rollback &&
    (!Number.isSafeInteger(p.MaxBytes) || !Number.isSafeInteger(p.ReserveBytes))
  )
    throw Error("unsafe_capacity");
  const wasSetup = setup.value;
  const savePage = page.value;
  saving.value = true;
  try {
    read(
      await api(rollback ? "rollback" : "save", {
        Settings: {
          ...p,
          Users: users.value.trim()
            ? users.value
                .trim()
                .split(/[,，\s]+/)
                .map(Number)
            : [],
          Step: setup.value ? step : p.Step,
        },
      }),
    );
    if ((wasSetup || rollback) && page.value === savePage)
      navigate(settings.value!.Step);
    message.value = t("已保存", "Saved", "已儲存");
  } finally {
    saving.value = false;
  }
}
async function rollbackConfig() {
  if (
    await confirmAction(
      t("回滚配置？", "Roll back configuration?", "回復設定？"),
      t(
        "将恢复上一版本的配置。",
        "Restore the previous configuration revision.",
        "將恢復上一版本的設定。",
      ),
    )
  )
    await save(page.value, true);
}
async function proxy(op: string, value = "") {
  const res = await api("proxy/" + op, { Value: value });
  if (op === "switch") live.value = await api<Snapshot>("snapshot");
  if (op === "nodes") nodes.value = res;
  if (op === "subscribe") {
    subscription.value = "";
    nodes.value = await api("proxy/nodes", {});
  }
  if (op === "refresh") nodes.value = await api("proxy/nodes", {});
  message.value = t("操作成功", "Success");
}
async function telegram(op: string) {
  if (
    op === "logout" &&
    !(await confirmAction(
      t(
        "注销本地 Telegram 会话？",
        "Remove the local Telegram session?",
        "登出本機 Telegram 工作階段？",
      ),
      t(
        "此操作会停止服务并移除本地会话。",
        "This stops services and removes the local session.",
        "此操作會停止服務與移除本機工作階段。",
      ),
    ))
  )
    return;
  const value = answer.value;
  answer.value = "";
  await api("telegram/" + op, { Value: value, ID: login.value.Prompt || "" });
  live.value = await api<Snapshot>("snapshot");
  read(await api<ConfigView>("config"));
}
function detect() {
  const id = login.value.Account?.ID;
  if (!id) throw Error("telegram");
  settings.value!.Owner = id;
  users.value = Array.from(
    new Set([
      id,
      ...users.value
        .split(/[,，\s]+/)
        .map(Number)
        .filter(Boolean),
    ]),
  ).join(", ");
}
async function toggle() {
  if (
    view.value.Enabled &&
    !(await confirmAction(
      t("停止服务？", "Stop services?", "停止服務？"),
      t(
        "Bot 和下载调度器将停止运行。",
        "The bot and download scheduler will stop.",
        "Bot 與下載排程器將停止執行。",
      ),
    ))
  )
    return;
  read(await api(view.value.Enabled ? "stop" : "start"));
  if (view.value.Enabled) navigate(0);
}
const label = (s: string) =>
  (
    ({
      stage: steps.value[7],
      storage: steps.value[8],
      database: t("任务数据库", "Task database", "任務資料庫"),
      proxy: steps.value[3],
      telegram: "Telegram",
      bot: "Bot",
    }) as Record<string, string>
  )[s] || s;
</script>
<template>
  <AppShell
    :authenticated="!!csrf && !!settings"
    :page="page"
    :steps="steps"
    :icons="icons"
    :groups="groups"
    @navigate="navigate"
  >
    <form
      v-if="!csrf"
      class="access panel"
      @submit.prevent="run(signIn, $event)"
    >
      <div class="access-heading">
        <div class="brand-mark"><Vault aria-hidden="true" /></div>
        <p class="eyebrow">
          {{
            create
              ? t(
                  "首次初始化 · 1 / 10",
                  "First-time setup · 1 / 10",
                  "首次初始化 · 1 / 10",
                )
              : t("管理控制台", "Management console", "管理控制台")
          }}
        </p>
        <h1>
          {{
            create
              ? steps[1]
              : t("管理员登录", "Administrator sign in", "管理員登入")
          }}
        </h1>
        <p>
          {{
            create
              ? t(
                  "创建管理员以安全地配置 TeleVault。",
                  "Create an administrator to securely configure TeleVault.",
                  "建立管理員以安全設定 TeleVault。",
                )
              : t(
                  "登录以管理下载和归档。",
                  "Sign in to manage downloads and archives.",
                  "登入以管理下載與歸檔。",
                )
          }}
        </p>
      </div>
      <label v-if="create"
        >{{
          t(
            "初始化令牌（查看首次启动日志或 /data/setup-token）",
            "Setup token (see first-start logs or /data/setup-token)",
            "初始化權杖（查看首次啟動日誌或 /data/setup-token）",
          )
        }}
        <input
          v-model="setupToken"
          type="password"
          required
          autocomplete="off"
        />
      </label>
      <label
        >{{
          t(
            "管理员密码 · 至少 12 个字符",
            "Admin password · 12 characters minimum",
            "管理員密碼 · 至少 12 個字元",
          )
        }}
        <input
          v-model="pass"
          type="password"
          minlength="12"
          maxlength="256"
          required
          :autocomplete="create ? 'new-password' : 'current-password'"
        />
      </label>
      <button :disabled="busy || !loaded">
        {{ create ? steps[1] : t("登录", "Sign in", "登入") }}
      </button>
    </form>
    <div
      v-else-if="settings"
      class="stack"
      :class="{ 'workspace-narrow': [2, 4, 5, 6, 7, 9, 10, 13].includes(page) }"
    >
      <PageHeader
        :title="steps[page]"
        :description="descriptions[page]"
        :eyebrow="
          setup && page >= 2 && page <= 10
            ? t('首次初始化', 'First-time setup', '首次初始化')
            : groups.find((g) => g.pages.includes(page))?.name
        "
      >
        <StatusBadge
          v-if="page === 10"
          :tone="
            !view.Enabled ? 'neutral' : live.Online ? 'success' : 'warning'
          "
          >{{ serviceText }}</StatusBadge
        >
      </PageHeader>
      <div
        v-if="setup && page >= 2 && page <= 10"
        class="wizard"
        data-testid="setup-progress"
      >
        <div class="row">
          <strong>{{
            t("初始化进度", "Setup progress", "初始化進度")
          }}</strong><span class="spacer"></span
          ><small
            >{{ t("步骤", "Step", "步驟") }} {{ settings.Step }} / 10</small
          >
        </div>
        <ol :aria-label="t('初始化进度', 'Setup progress', '初始化進度')">
          <li
            v-for="n in 9"
            :key="n"
            :class="{
              done: n < settings.Step,
              current: n + 1 === settings.Step,
            }"
            :title="steps[n + 1]"
          />
        </ol>
        <p>
          {{ t("当前配置步骤", "Saved setup step", "目前設定步驟") }}:
          {{ steps[settings.Step] }}
        </p>
      </div>
      <fieldset
        :aria-busy="busy"
        :disabled="saving && [2, 3, 4, 5, 6, 7, 8, 9, 10].includes(page)"
      >
        <Transition name="page">
          <div :key="page" class="page-body" :data-page="page">
            <Dashboard
              v-if="page === 0"
              :live="live"
              :settings="settings"
              :service-text="serviceText"
              :service-enabled="!!view.Enabled"
              :steps="steps"
              @navigate="navigate"
            />
            <LogViewer v-else-if="page === 12" />
            <About v-else-if="page === 13" :build="view.Build" />
            <section v-else-if="page === 11" class="panel">
              <Queue :tasks="tasks" />
            </section>
            <section
              v-else
              :class="
                page === 8
                  ? 'storage-workspace'
                  : page === 3
                    ? 'proxy-workspace'
                    : 'panel form-panel'
              "
            >
              <template v-if="page === 2">
                <div class="form-header">
                  <h2>
                    {{ t("连接参数", "Connection settings", "連線參數") }}
                  </h2>
                  <p>
                    {{
                      t(
                        "仅通过指定代理访问 Telegram。",
                        "Telegram access uses the configured proxy.",
                        "僅透過指定代理存取 Telegram。",
                      )
                    }}
                  </p>
                </div>
                <div class="grid connection-fields">
                  <label>WebAPI<input v-model.trim="settings.WebAPI" /></label>
                  <label>SOCKS5<input v-model.trim="settings.Socks" /></label>
                  <label class="wide-field"
                    >Management Key<input
                      type="password"
                      autocomplete="off"
                      v-model="settings.Key"
                      :placeholder="view.HasKey ? configured : ''"
                  /></label>
                </div>
              </template>
              <template v-if="page === 3">
                <div class="proxy-controls">
                  <section class="panel proxy-connection">
                    <h2>
                      {{ t("当前连接", "Current connection", "目前連線") }}
                    </h2>
                    <article class="row connection-summary">
                      <Globe aria-hidden="true" />
                      <div>
                        <h3>
                          {{
                            live.Proxy?.Node ||
                            t(
                              "未获取当前节点",
                              "Current node unavailable",
                              "未取得目前節點",
                            )
                          }}
                        </h3>
                        <small>v2rayN {{ live.Proxy?.Version || "—" }}</small>
                      </div>
                      <span class="spacer"></span
                      ><StatusBadge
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
                    </article>
                    <div class="row">
                      <button @click="run(() => proxy('test'), $event)">
                        <Activity aria-hidden="true" />{{
                          t("测试连接", "Test connection", "測試連線")
                        }}</button
                      ><button
                        class="tonal"
                        @click="run(() => proxy('nodes'), $event)"
                      >
                        <RefreshCw aria-hidden="true" />{{
                          t("加载节点", "Load nodes", "載入節點")
                        }}
                      </button>
                    </div>
                  </section>
                  <section class="panel proxy-subscription">
                    <h2>{{ t("订阅管理", "Subscriptions", "訂閱管理") }}</h2>
                    <form
                      @submit.prevent="
                        run(() => proxy('subscribe', subscription), $event)
                      "
                    >
                      <label
                        >{{ t("订阅地址", "Subscription URL", "訂閱網址")
                        }}<input
                          type="password"
                          autocomplete="off"
                          required
                          v-model="subscription"
                          placeholder="https://…"
                      /></label>
                      <div class="row">
                        <button class="tonal">
                          {{
                            t(
                              "导入或更新订阅",
                              "Import or update subscription",
                              "匯入或更新訂閱",
                            )
                          }}
                        </button>
                        <button
                          type="button"
                          class="tonal"
                          @click="run(() => proxy('refresh'), $event)"
                        >
                          <RefreshCw aria-hidden="true" />{{
                            t(
                              "立即更新订阅",
                              "Refresh subscriptions",
                              "立即更新訂閱",
                            )
                          }}
                        </button>
                      </div>
                      <small>{{
                        t(
                          "已启用的订阅每 24 小时自动更新。",
                          "Enabled subscriptions refresh automatically every 24 hours.",
                          "已啟用的訂閱每 24 小時自動更新。",
                        )
                      }}</small>
                      <small v-if="live.Subscriptions"
                        >{{
                          t(
                            "已启用订阅",
                            "Enabled subscriptions",
                            "已啟用訂閱",
                          )
                        }}: {{ live.Subscriptions.Enabled }} ·
                        {{ t("最近更新", "Last update", "最近更新") }}:
                        {{
                          live.Subscriptions.LastUpdate
                            ? new Date(
                                live.Subscriptions.LastUpdate * 1000,
                              ).toLocaleString()
                            : "—"
                        }}</small
                      >
                    </form>
                  </section>
                </div>
                <section class="panel proxy-directory">
                  <div class="proxy-directory-header">
                    <h2>
                      {{ steps[3] }} <small>({{ nodes.length }})</small>
                    </h2>
                    <label v-if="nodes.length">
                      {{ t("搜索节点", "Search nodes", "搜尋節點") }}
                      <input v-model="nodeSearch" type="search" />
                    </label>
                  </div>
                  <EmptyState
                    v-if="!nodes.length"
                    :title="t('暂无节点', 'No nodes loaded', '暫無節點')"
                    :description="
                      t(
                        '加载节点以选择连接。',
                        'Load nodes to select a connection.',
                        '載入節點以選擇連線。',
                      )
                    "
                  />
                  <EmptyState
                    v-if="nodes.length && !visibleNodes.length"
                    :title="
                      t('没有匹配节点', 'No matching nodes', '沒有符合的節點')
                    "
                  />
                  <div class="node-grid">
                    <button
                      v-for="node in visibleNodes"
                      :key="node.ID"
                      class="node-tile"
                      type="button"
                      :aria-label="node.Name || node.ID"
                      :title="node.Name || node.ID"
                      :aria-pressed="node.ID === live.Proxy?.NodeID"
                      @click="run(() => proxy('switch', node.ID), $event)"
                    >
                      <span class="node-tile-icon"
                        ><Globe aria-hidden="true" />
                        <span
                          v-if="node.ID === live.Proxy?.NodeID"
                          class="node-current"
                        >
                          {{ t("当前", "Current", "目前") }}
                        </span>
                      </span>
                      <strong>{{ node.Name || node.ID }}</strong>
                    </button>
                  </div>
                </section>
              </template>
              <template v-if="page === 4">
                <article class="row connection-summary">
                  <Smartphone aria-hidden="true" />
                  <div>
                    <h3>Telegram</h3>
                    <p>
                      {{ login.Account?.Username || "—" }}
                      {{ login.Account?.ID || "" }}
                    </p>
                  </div>
                  <span class="spacer"></span
                  ><StatusBadge :state="login.State">{{
                    text(login.State) || "—"
                  }}</StatusBadge>
                </article>
                <div class="notice">
                  <AlertCircle aria-hidden="true" />{{
                    t(
                      "登录或本地注销会停止服务。请在 Telegram 设备管理中撤销远端授权。",
                      "Sign-in or local sign-out stops services. Revoke remote access in Telegram Devices.",
                      "登入或本機登出會停止服務。請在 Telegram 裝置管理中撤銷遠端授權。",
                    )
                  }}
                </div>
                <div v-if="!login.Pending" class="login-choice">
                  <div class="section-heading">
                    <h2>
                      {{
                        t("登录主账号", "Sign in to your account", "登入主帳號")
                      }}
                    </h2>
                    <p>
                      {{
                        t(
                          "选择手机号或使用另一台设备的 Telegram 扫码。",
                          "Use your phone number or scan from Telegram on another device.",
                          "使用手機號碼或在另一台裝置的 Telegram 掃碼。",
                        )
                      }}
                    </p>
                  </div>
                  <div class="row">
                    <button @click="run(() => telegram('code'), $event)">
                      <Smartphone aria-hidden="true" />{{
                        t("手机号登录", "Phone sign-in", "手機號碼登入")
                      }}</button
                    ><button
                      class="tonal"
                      @click="run(() => telegram('qr'), $event)"
                    >
                      {{ t("扫码登录", "QR sign-in", "掃碼登入") }}
                    </button>
                  </div>
                  <div class="row login-signout">
                    <div class="spacer">
                      <strong>{{
                        t("本地会话", "Local session", "本機工作階段")
                      }}</strong>
                      <p>
                        {{
                          t(
                            "移除已保存的本地授权，以便重新登录。",
                            "Remove saved authorization to sign in again.",
                            "移除已儲存的授權資訊，以重新登入。",
                          )
                        }}
                      </p>
                    </div>
                    <button
                      class="danger"
                      @click="run(() => telegram('logout'), $event)"
                    >
                      {{ t("本地注销", "Sign out locally", "本機登出") }}
                    </button>
                  </div>
                </div>
                <div v-else class="login-flow">
                  <div class="login-flow-body">
                    <div v-if="login.QR" class="qr-panel">
                      <img
                        :src="'data:image/png;base64,' + login.QR"
                        alt="Telegram QR"
                      />
                      <h3>
                        {{
                          t(
                            "使用 Telegram 扫描二维码",
                            "Scan with Telegram",
                            "使用 Telegram 掃描二維碼",
                          )
                        }}
                      </h3>
                      <p>
                        {{
                          t(
                            "等待登录确认…",
                            "Waiting for sign-in confirmation…",
                            "等待登入確認…",
                          )
                        }}
                      </p>
                    </div>
                    <form
                      class="login-prompt"
                      v-if="login.Prompt"
                      @submit.prevent="run(() => telegram('input'), $event)"
                    >
                      <label
                        >{{ promptName
                        }}<input
                          :type="login.Prompt === 'phone' ? 'tel' : 'password'"
                          autocomplete="off"
                          required
                          v-model="answer"
                      /></label>
                      <div class="row">
                        <button>{{ text("confirm") }}</button>
                      </div>
                    </form>
                    <p class="login-wait" v-if="!login.QR && !login.Prompt">
                      <LoaderCircle aria-hidden="true" />
                      {{
                        t(
                          "等待 Telegram 响应…",
                          "Waiting for Telegram…",
                          "等待 Telegram 回應…",
                        )
                      }}
                    </p>
                  </div>
                  <div class="row login-flow-actions">
                    <button
                      class="outlined"
                      @click="run(() => telegram('cancel'), $event)"
                    >
                      {{ text("cancel") }}
                    </button>
                  </div>
                </div>
                <p v-if="login.Failed" role="alert" class="notice">
                  {{ text("telegram") }}
                </p>
              </template>
              <template v-if="page === 5">
                <div class="section-heading">
                  <h2>{{ t("Bot 连接", "Bot connection", "Bot 連線") }}</h2>
                </div>
                <article class="row connection-summary">
                  <Bot aria-hidden="true" /><strong>{{
                    live.Bot || "Telegram Bot"
                  }}</strong
                  ><span class="spacer"></span
                  ><StatusBadge :tone="live.Online ? 'success' : 'neutral'">{{
                    live.Online
                      ? t("在线", "Online", "上線")
                      : live.Online === false
                        ? text("offline")
                        : "—"
                  }}</StatusBadge>
                </article>
                <label
                  >Bot Token<input
                    type="password"
                    autocomplete="off"
                    v-model="settings.Token"
                    :placeholder="view.HasToken ? configured : ''"
                /></label>
                <div class="row">
                  <button
                    class="tonal"
                    @click="
                      run(async () => {
                        await save(5);
                        const b = await api('bot');
                        message = '@' + b.Username + ' · ' + b.ID;
                      }, $event)
                    "
                  >
                    {{
                      t("保存并检测身份", "Save & identify", "儲存並偵測身分")
                    }}
                  </button>
                </div>
              </template>
              <template v-if="page === 6">
                <div class="section-heading">
                  <h2>{{ t("访问控制", "Access control", "存取控制") }}</h2>
                </div>
                <div class="row">
                  <button
                    class="tonal"
                    @click="run(async () => detect(), $event)"
                  >
                    {{ t("检测主账号", "Detect account", "偵測主帳號") }}
                  </button>
                </div>
                <label
                  >Owner ID<input type="number" v-model.number="settings.Owner"
                /></label>
                <label
                  >{{
                    t(
                      "授权 ID（包括主账号，逗号分隔）",
                      "Authorized IDs, including owner (comma separated)",
                      "授權 ID（含主帳號，以逗號分隔）",
                    )
                  }}<input v-model="users"
                /></label>
              </template>
              <template v-if="page === 7">
                <article class="staging-usage">
                  <h3>
                    {{ t("暂存使用情况", "Staging usage", "暫存使用情況") }}
                  </h3>
                  <strong class="metric-value"
                    >{{ bytes(live.Bytes) }} /
                    {{ bytes(settings.MaxBytes) }}</strong
                  ><ProgressBar
                    :value="live.Bytes"
                    :max="settings.MaxBytes"
                    :label="steps[7]"
                  />
                  <p>
                    {{ live.Files ?? "—" }}
                    {{ t("个文件", "files", "個檔案") }} ·
                    {{ bytes(live.Free) }} {{ t("可用", "free", "可用") }}
                  </p>
                </article>
                <label
                  >{{ t("暂存路径", "Staging path", "暫存路徑")
                  }}<SelectField
                    v-model="settings.Stage"
                    :label="t('暂存路径', 'Staging path', '暫存路徑')"
                    :options="
                      (view.Stages ?? []).map((value) => ({
                        value,
                        label: value,
                      }))
                    "
                /></label>
                <div class="section-heading">
                  <h2>{{ t("容量策略", "Capacity policy", "容量策略") }}</h2>
                  <p>
                    {{
                      t(
                        "设置暂存上限与必须保留的可用空间。",
                        "Limit staging use and preserve available disk space.",
                        "設定暫存上限與必須保留的可用空間。",
                      )
                    }}
                  </p>
                </div>
                <div class="grid staging-capacity">
                  <CapacityField
                    :label="t('容量上限', 'Capacity', '容量上限')"
                    v-model="settings.MaxBytes"
                    :exact="view.MaxBytesExact"
                  />
                  <CapacityField
                    :label="t('保留空间', 'Reserved', '保留空間')"
                    v-model="settings.ReserveBytes"
                    :exact="view.ReserveBytesExact"
                  />
                </div>
                <div class="section-heading">
                  <h2>
                    {{ t("下载并发", "Download concurrency", "下載並行") }}
                  </h2>
                </div>
                <div class="grid staging-concurrency">
                  <FormField :label="t('线程', 'Threads', '執行緒')"
                    ><input type="number" v-model.number="settings.Threads"
                  /></FormField>
                  <FormField :label="t('并行数', 'Parallelism', '並行數')"
                    ><input type="number" v-model.number="settings.Limit"
                  /></FormField>
                </div>
              </template>
              <template v-if="page === 8">
                <Storage :live="live.Storage" :progress="live.ArchiveProgress">
                  <template #default-target>
                    <label class="default-target-field">
                      {{ t("默认目标 ID", "Default target ID", "預設目標 ID") }}
                      <input
                        v-model.trim="settings.Backend"
                        pattern="[A-Za-z0-9_-]{1,64}"
                        placeholder="media"
                      />
                    </label>
                    <ConfigActions
                      v-if="!login.Pending"
                      :revision="settings.Revision"
                      :save="() => save()"
                      :advance="setup ? () => save(page + 1) : undefined"
                      :rollback="view.CanRollback ? rollbackConfig : undefined"
                    />
                  </template>
                </Storage>
              </template>
              <template v-if="page === 9">
                <div class="row">
                  <button
                    @click="
                      run(async () => {
                        checks = await api('check');
                      }, $event)
                    "
                  >
                    <RefreshCw aria-hidden="true" />{{ steps[9] }}
                  </button>
                </div>
                <EmptyState
                  v-if="!Object.keys(checks).length"
                  :title="
                    t('尚未执行检查', 'No checks run yet', '尚未執行檢查')
                  "
                />
                <div class="data-list">
                  <div v-for="(ok, k) in checks" :key="k" class="data-row">
                    <strong>{{ label(k) }}</strong><StatusBadge
                      :tone="ok ? 'success' : 'error'"
                      >{{
                        ok
                          ? t("通过", "Passed", "通過")
                          : t("未通过", "Failed", "未通過")
                      }}</StatusBadge
                    >
                  </div>
                </div>
              </template>
              <template v-if="page === 10">
                <article class="row connection-summary">
                  <Server aria-hidden="true" />
                  <div>
                    <h3>
                      {{
                        t(
                          "Bot 与下载调度器",
                          "Bot and download scheduler",
                          "Bot 與下載排程器",
                        )
                      }}
                    </h3>
                    <p>{{ live.Bot || "—" }}</p>
                  </div>
                  <span class="spacer"></span
                  ><StatusBadge :tone="view.Enabled ? 'running' : 'neutral'">{{
                    serviceText
                  }}</StatusBadge>
                </article>
                <div class="row">
                  <button
                    :class="{ danger: view.Enabled }"
                    @click="run(toggle, $event)"
                  >
                    {{
                      view.Enabled
                        ? t("停止服务", "Stop services", "停止服務")
                        : t(
                            "启动 Bot 和下载调度器",
                            "Start bot and scheduler",
                            "啟動 Bot 與下載排程器",
                          )
                    }}
                  </button>
                </div>
              </template>
              <ConfigActions
                v-if="
                  !login.Pending &&
                  page !== 8 &&
                  (setup || [2, 5, 6, 7].includes(page) || view.CanRollback)
                "
                :revision="settings.Revision"
                :save="[2, 5, 6, 7].includes(page) ? () => save() : undefined"
                :advance="setup && page < 10 ? () => save(page + 1) : undefined"
                :rollback="view.CanRollback ? rollbackConfig : undefined"
              />
            </section>
          </div>
        </Transition>
      </fieldset>
    </div>
    <div v-else class="empty-state">
      <LoaderCircle aria-hidden="true" />{{
        t("正在加载配置…", "Loading configuration…", "正在載入設定…")
      }}
    </div>
  </AppShell>
  <ConfirmDialog />
  <Feedback />
</template>
