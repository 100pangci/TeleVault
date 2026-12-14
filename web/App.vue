<script setup lang="ts">
import { ref, computed, watch, onMounted } from "vue";
import {
  Vault,
  LayoutDashboard,
  ListChecks,
  Settings2,
  LogOut,
  HardDrive,
  Globe,
  Send,
  Activity,
  Download,
  Archive,
  RefreshCw,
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
  strategyLabel,
  type Settings,
  type Task,
} from "./client";
import Storage from "./Storage.vue";
import Queue from "./Queue.vue";
const create = ref(false),
  loaded = ref(false),
  pass = ref(""),
  setupToken = ref(""),
  page = ref(2),
  settings = ref<Settings>(),
  view = ref<any>({}),
  live = ref<any>({}),
  users = ref(""),
  subscription = ref(""),
  nodes = ref<any[]>([]),
  answer = ref(""),
  checks = ref<Record<string, boolean>>({});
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
]);
const menus = [0, 11, 2, 3, 4, 5, 6, 7, 8, 9, 10],
  icons = [
    LayoutDashboard,
    Settings2,
    Settings2,
    Globe,
    Send,
    Send,
    Settings2,
    HardDrive,
    Archive,
    ListChecks,
    Activity,
    Download,
  ];
const login = computed(() => live.value.Login || {}),
  tasks = computed<Task[]>(() => live.value.Tasks || []);
const active = computed(() =>
  tasks.value.filter((j) => ["DOWNLOADING", "RESOLVING"].includes(j.state)),
);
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
const metrics = computed(
  () =>
    [
      [
        Download,
        t("下载速度", "Download rate", "下載速度"),
        bytes(live.value.Speed) + "/s",
      ],
      [Activity, t("运行中", "Running", "執行中"), live.value.Running ?? "—"],
      [
        Archive,
        t("等待归档", "Awaiting archive", "等待歸檔"),
        live.value.Waiting ?? "—",
      ],
      [
        ListChecks,
        t("待审批归档", "Archive approvals", "待審批歸檔"),
        (live.value.Storage?.Requests || []).filter(
          (r: any) => r.State === "pending",
        ).length,
      ],
      [
        HardDrive,
        steps.value[7],
        bytes(live.value.Bytes) + " / " + bytes(settings.value?.MaxBytes),
      ],
      [
        Send,
        "Telegram",
        login.value.Account?.Username || login.value.Account?.ID || "—",
      ],
      [Send, "Bot", live.value.Bot || "—"],
      [Globe, "v2rayN", live.value.Proxy?.Version || "—"],
      [Globe, steps.value[3], live.value.Proxy?.Node || "—"],
      [Activity, "tdl", live.value.TDL || "—"],
    ] as const,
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
    answer.value = "";
    subscription.value = "";
    checks.value = {};
  }
});
function navigate(n: number) {
  page.value = n;
  message.value = "";
  failure.value = "";
  window.scrollTo(0, 0);
}
function read(res: any) {
  view.value = res;
  settings.value = res.Settings;
  users.value = (res.Settings.Users || []).join(", ");
}
async function open() {
  read(await api("config"));
  navigate(view.value.Enabled ? 0 : settings.value!.Step);
  stream?.close();
  stream = new EventSource("/api/events");
  stream.onmessage = (e) => (live.value = JSON.parse(e.data));
  stream.onerror = async () => {
    if (!(await api("session")).CSRF) csrf.value = "";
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
  csrf.value = (await api("login", { Password: v, Create: create.value, SetupToken: token })).CSRF;
  create.value = false;
  await open();
}
async function save(step = page.value, rollback = false) {
  const p = settings.value!;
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
        Step: step,
      },
    }),
  );
  navigate(settings.value!.Step);
  message.value = t("已保存", "Saved", "已儲存");
}
async function proxy(op: string, value = "") {
  const res = await api("proxy/" + op, { Value: value });
  if (op === "nodes") nodes.value = res;
  if (op === "subscribe") subscription.value = "";
  message.value = t("操作成功", "Success");
}
async function telegram(op: string) {
  if (
    op === "logout" &&
    !confirm(
      t(
        "注销本地 Telegram 会话？",
        "Remove the local Telegram session?",
        "登出本機 Telegram 工作階段？",
      ),
    )
  )
    return;
  const value = answer.value;
  answer.value = "";
  await api("telegram/" + op, { Value: value, ID: login.value.Prompt || "" });
  live.value = await api("snapshot");
  read(await api("config"));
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
  <header>
    <div class="brand"><Vault />TeleVault</div>
    <div class="row">
      <select v-model="lang" aria-label="Language">
        <option value="zh-CN">简体中文</option>
        <option value="zh-TW">繁體中文</option>
        <option value="en">English</option></select
      ><button
        v-if="csrf"
        class="plain"
        aria-label="Logout"
        @click="
          run(async () => {
            await api('logout');
            csrf = '';
          })
        "
      >
        <LogOut />
      </button>
    </div>
  </header>
  <form v-if="!csrf" class="access" @submit.prevent="run(signIn)">
    <small v-if="create">01 / 10</small>
    <h1>
      {{
        create
          ? steps[1]
          : t("管理员登录", "Administrator sign in", "管理員登入")
      }}
    </h1>
    <label v-if="create">{{ t("初始化令牌（查看首次启动日志或 /data/setup-token）", "Setup token (see first-start logs or /data/setup-token)", "初始化權杖（查看首次啟動日誌或 /data/setup-token）") }}
      <input v-model="setupToken" type="password" required autocomplete="off" />
    </label>
    <label
      >{{
        t(
          "管理员密码 · 至少 12 个字符",
          "Admin password · 12 characters minimum",
          "管理員密碼 · 至少 12 個字元",
        )
      }}<input
        v-model="pass"
        type="password"
        minlength="12"
        maxlength="256"
        required
        :autocomplete="create ? 'new-password' : 'current-password'"
    /></label>
    <p v-if="failure" role="alert">{{ text(failure) }}</p>
    <button :disabled="busy || !loaded">
      {{ create ? steps[1] : t("登录", "Sign in", "登入") }}
    </button>
  </form>
  <main v-else-if="settings">
    <nav>
      <button
        v-for="n in menus"
        :key="n"
        :class="{ active: page === n }"
        @click="navigate(n)"
      >
        <component :is="icons[n]" />{{ steps[n] }}
      </button>
    </nav>
    <div class="stack">
      <div class="row">
        <h1>{{ steps[page] }}</h1>
        <span class="spacer"></span
        ><small v-if="page > 0 && page <= 10">{{ page }} / 10</small>
      </div>
      <div v-if="page > 0 && page <= 10" class="steps">
        <span v-for="n in 10" :key="n" :class="{ done: n <= page }"></span>
      </div>
      <div
        v-if="failure || message || busy"
        class="notice"
        :role="failure ? 'alert' : 'status'"
      >
        {{
          busy
            ? t("处理中…", "Working…", "處理中…")
            : failure
              ? text(failure)
              : message
        }}
      </div>
      <fieldset :disabled="busy">
        <section v-if="page === 0">
          <div class="grid">
            <article
              v-for="[icon, name, value] in metrics"
              :key="name"
              class="metric"
            >
              <component :is="icon" /><small>{{ name }}</small
              ><strong>{{ value }}</strong>
            </article>
          </div>
          <p v-for="b in live.Storage?.Targets || []" :key="b.Name">
            {{ b.Name }} · {{ strategyLabel(b.Strategy) }} ·
            {{
              live.Storage?.Status?.[b.Name]?.Ready
                ? "✓"
                : live.Storage?.Status?.[b.Name]
                  ? "×"
                  : "—"
            }}
            · {{ bytes(live.Storage?.Status?.[b.Name]?.Free) }} /
            {{ bytes(live.Storage?.Status?.[b.Name]?.Total) }}
          </p>
          <p v-for="j in active" :key="j.id">
            {{ j.source.peer }} · {{ text(j.state) }} · {{ bytes(j.bytes) }} /
            {{ bytes(j.total) }}
          </p>
          <h3>{{ t("最近错误", "Recent errors", "最近錯誤") }}</h3>
          <p>{{ text(live.Error) || "—" }}</p>
          <p v-for="j in tasks.filter((v) => v.error).slice(0, 5)" :key="j.id">
            {{ j.source.peer }} · {{ text(j.error) }}
          </p>
        </section>
        <section v-else-if="page === 11"><Queue :tasks="tasks" /></section>
        <section v-else>
          <template v-if="page === 2"
            ><label>WebAPI<input v-model.trim="settings.WebAPI" /></label
            ><label>SOCKS5<input v-model.trim="settings.Socks" /></label
            ><label
              >Management Key<input
                type="password"
                autocomplete="off"
                v-model="settings.Key"
                :placeholder="view.HasKey ? configured : ''" /></label
          ></template>
          <template v-if="page === 3"
            ><p>
              v2rayN {{ live.Proxy?.Version }} · {{ live.Proxy?.Node || "—" }} ·
              {{ live.Proxy?.Healthy ? "✓" : text("offline") }}
            </p>
            <div class="row">
              <button @click="run(() => proxy('test'))">
                {{
                  t("测试连接", "Test connection", "測試連線")
                }}</button><button
                class="tonal"
                @click="run(() => proxy('nodes'))"
              >
                {{ t("加载节点", "Load nodes", "載入節點") }}
              </button>
            </div>
            <form
              class="row"
              @submit.prevent="run(() => proxy('subscribe', subscription))"
            >
              <input
                type="password"
                autocomplete="off"
                required
                v-model="subscription"
                placeholder="https://…"
              /><button>
                {{
                  t(
                    "导入或更新订阅",
                    "Import or update subscription",
                    "匯入或更新訂閱",
                  )
                }}
              </button>
            </form>
            <button
              class="tonal"
              v-for="node in nodes"
              :key="node.ID"
              @click="run(() => proxy('switch', node.ID))"
            >
              {{ node.Name || node.ID }}
            </button></template
          >
          <template v-if="page === 4"
            ><p>
              {{ text(login.State) || "—" }} · {{ login.Account?.Username }}
              {{ login.Account?.ID || "" }}
            </p>
            <p>
              {{
                t(
                  "登录或本地注销会停止服务。请在 Telegram 设备管理中撤销远端授权。",
                  "Sign-in or local sign-out stops services. Revoke remote access in Telegram Devices.",
                  "登入或本機登出會停止服務。請在 Telegram 裝置管理中撤銷遠端授權。",
                )
              }}
            </p>
            <div class="row" v-if="!login.Pending">
              <button @click="run(() => telegram('code'))">
                {{
                  t("手机号登录", "Phone sign-in", "手機號碼登入")
                }}</button><button
                class="tonal"
                @click="run(() => telegram('qr'))"
              >
                {{ t("扫码登录", "QR sign-in", "掃碼登入") }}</button
              ><button class="plain" @click="run(() => telegram('logout'))">
                {{ t("本地注销", "Sign out locally", "本機登出") }}
              </button>
            </div>
            <template v-else
              ><img
                v-if="login.QR"
                :src="'data:image/png;base64,' + login.QR"
                alt="Telegram QR"
              />
              <form
                v-if="login.Prompt"
                @submit.prevent="run(() => telegram('input'))"
              >
                <label
                  >{{ promptName
                  }}<input
                    type="password"
                    autocomplete="off"
                    required
                    v-model="answer" /></label
                ><button>{{ text("confirm") }}</button>
              </form>
              <button class="plain" @click="run(() => telegram('cancel'))">
                {{ text("cancel") }}
              </button></template
            >
            <p v-if="login.Failed" role="alert">
              {{ text("telegram") }}
            </p></template
          >
          <template v-if="page === 5"
            ><label
              >Bot Token<input
                type="password"
                autocomplete="off"
                v-model="settings.Token"
                :placeholder="view.HasToken ? configured : ''" /></label
            ><button
              class="tonal"
              @click="
                run(async () => {
                  await save(5);
                  const b = await api('bot');
                  message = '@' + b.Username + ' · ' + b.ID;
                })
              "
            >
              {{ t("保存并检测身份", "Save & identify", "儲存並偵測身分") }}
            </button></template
          >
          <template v-if="page === 6"
            ><button class="tonal" @click="run(async () => detect())">
              {{ t("检测主账号", "Detect account", "偵測主帳號") }}</button
            ><label
              >Owner ID<input
                type="number"
                v-model.number="settings.Owner" /></label
            ><label
              >{{
                t(
                  "授权 ID（包括主账号，逗号分隔）",
                  "Authorized IDs, including owner (comma separated)",
                  "授權 ID（含主帳號，以逗號分隔）",
                )
              }}<input v-model="users" /></label
          ></template>
          <template v-if="page === 7"
            ><p>
              {{ live.Files ?? "—" }} · {{ bytes(live.Bytes) }} /
              {{ bytes(live.Free) }} {{ t("可用", "free") }}
            </p>
            <label
              >{{ steps[7]
              }}<select v-model="settings.Stage">
                <option v-for="path in view.Stages" :key="path">
                  {{ path }}
                </option>
              </select></label
            >
            <div class="grid">
              <label
                >{{ t("容量上限", "Capacity", "容量上限") }} (B)<input
                  type="number"
                  v-model.number="settings.MaxBytes" /></label
              ><label
                >{{ t("保留空间", "Reserved", "保留空間") }} (B)<input
                  type="number"
                  v-model.number="settings.ReserveBytes" /></label
              ><label
                >{{ t("线程", "Threads", "執行緒")
                }}<input
                  type="number"
                  v-model.number="settings.Threads" /></label
              ><label
                >{{ t("并行数", "Parallelism", "並行數")
                }}<input type="number" v-model.number="settings.Limit"
              /></label></div
          ></template>
          <template v-if="page === 8"
            ><label
              >{{ t("默认目标 ID", "Default target ID", "預設目標 ID")
              }}<input
                v-model.trim="settings.Backend"
                pattern="[A-Za-z0-9_-]{1,64}"
                placeholder="media" /></label
            ><Storage :live="live.Storage" :progress="live.ArchiveProgress"
          /></template>
          <template v-if="page === 9"
            ><button
              @click="
                run(async () => {
                  checks = await api('check');
                })
              "
            >
              <RefreshCw />{{ steps[9] }}
            </button>
            <p v-for="(ok, k) in checks" :key="k">
              {{ ok ? "✓" : "×" }} {{ label(k) }}
            </p></template
          >
          <template v-if="page === 10"
            ><p>Telegram Bot · {{ live.Bot || "—" }}</p>
            <button @click="run(toggle)">
              {{
                view.Enabled
                  ? t("停止服务", "Stop services", "停止服務")
                  : t(
                      "启动 Bot 和下载调度器",
                      "Start bot and scheduler",
                      "啟動 Bot 與下載排程器",
                    )
              }}
            </button></template
          >
          <div class="row" v-if="!login.Pending">
            <button v-if="page < 10" @click="run(() => save(page + 1))">
              {{
                t("保存并继续", "Save & continue", "儲存並繼續")
              }}</button><button
              v-if="[2, 5, 6, 7, 8].includes(page)"
              class="tonal"
              @click="run(() => save())"
            >
              {{ t("保存", "Save", "儲存") }}</button
            ><span class="spacer"></span><small>v{{ settings.Revision }}</small
            ><button
              v-if="view.CanRollback"
              class="plain"
              @click="run(() => save(page, true))"
            >
              {{ t("回滚配置", "Roll back", "回復設定") }}
            </button>
          </div>
        </section>
      </fieldset>
    </div>
  </main>
</template>
