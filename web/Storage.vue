<script setup lang="ts">
import { ref, computed } from "vue";
import { api, run, t, bytes, message } from "./client";
type Target = { kind: string; scan_dir?: string; mount_point: string };
type Backend = Target & {
  id: string;
  pattern?: string;
  number_group?: number;
  subdirectory: string;
  reserve_bytes: number;
};
const props = defineProps<{ live: any }>();
const targets = ref<Target[]>([]),
  draft = ref<Backend[]>([]),
  preview = ref<any>(),
  reviewed = ref("");
const policy = computed(() => JSON.stringify(draft.value));
const ready = computed(
  () => preview.value?.valid && reviewed.value === policy.value,
);
const report = computed(() =>
  ready.value ? preview.value.status : props.live,
);
async function load() {
  const res = await api("storage/read");
  targets.value = res.allowed;
  draft.value = res.backends;
  preview.value = null;
}
function pick(i: number, target: Target) {
  const old = draft.value[i];
  draft.value[i] = {
    ...target,
    id: old?.id || "media" + (i + 1),
    subdirectory: old?.subdirectory || "archive",
    reserve_bytes: old?.reserve_bytes || 0,
    ...(target.kind === "veracrypt"
      ? { pattern: "^vault([0-9]+)\\.hc$", number_group: 1 }
      : {}),
  };
}
function index(b: Backend) {
  return targets.value.findIndex(
    (v) =>
      v.kind === b.kind &&
      v.mount_point === b.mount_point &&
      v.scan_dir === b.scan_dir,
  );
}
async function check(apply: boolean) {
  if (apply && !ready.value) return;
  const snapshot = policy.value;
  const res = await api("storage/" + (apply ? "apply" : "preview"), {
    Policy: { backends: JSON.parse(snapshot) },
  });
  if (apply) {
    message.value = t("存储策略已保存", "Policy saved", "儲存策略已儲存");
    await load();
  } else {
    reviewed.value = snapshot;
    preview.value = res;
  }
}
const yn = (ok: boolean) => (ok ? t("是", "Yes") : t("否", "No"));
</script>
<template>
  <div class="row">
    <button class="tonal" @click="run(load)">
      {{ t("读取宿主机策略", "Load host policy", "讀取宿主機策略") }}</button
    ><button v-if="targets.length" @click="pick(draft.length, targets[0])">
      {{ t("添加目标", "Add target", "新增目標") }}
    </button>
  </div>
  <article v-for="(b, i) in draft" :key="i">
    <div class="grid">
      <label>ID<input v-model="b.id" /></label
      ><label
        >{{
          t(
            "类型 · 预期挂载点 · HC 扫描目录",
            "Type · Expected mount · HC scan directory",
            "類型 · 預期掛載點 · HC 掃描目錄",
          )
        }}<select
          :value="index(b)"
          @change="
            pick(i, targets[+($event.target as HTMLSelectElement).value])
          "
        >
          <option v-for="(v, j) in targets" :key="j" :value="j">
            {{ v.kind }} · {{ v.mount_point }} {{ v.scan_dir }}
          </option>
        </select></label
      >
      <template v-if="b.kind === 'veracrypt'"
        ><label
          >{{ t("匹配规则", "Filename pattern", "匹配規則")
          }}<input v-model="b.pattern" /></label
        ><label
          >{{ t("编号捕获组", "Number group", "編號擷取群組")
          }}<input type="number" v-model.number="b.number_group" /></label
      ></template>
      <label
        >{{ t("目标子目录", "Destination subdirectory", "目標子目錄")
        }}<input v-model="b.subdirectory" /></label
      ><label
        >{{ t("最低可用字节", "Minimum free bytes", "最低可用位元組")
        }}<input type="number" min="0" v-model.number="b.reserve_bytes"
      /></label>
    </div>
    <button class="plain" @click="draft.splice(i, 1)">
      {{ t("移除目标", "Remove target", "移除目標") }}
    </button>
  </article>
  <div v-if="draft.length" class="row">
    <button class="tonal" @click="run(() => check(false))">
      {{ t("验证并预览", "Validate & preview", "驗證並預覽") }}</button
    ><button :disabled="!ready" @click="run(() => check(true))">
      {{ t("应用策略", "Apply policy", "套用策略") }}
    </button>
  </div>
  <p v-if="preview?.error" role="alert">{{ preview.error }}</p>
  <h3>
    {{
      ready
        ? t("预览", "Preview", "預覽")
        : t("实际状态", "Live status", "實際狀態")
    }}
  </h3>
  <article v-for="b in report?.backends" :key="b.id">
    <strong>{{ b.id }} · {{ b.kind }} · {{ bytes(b.free_bytes) }}</strong>
    <p>{{ b.mount_point }} / {{ b.subdirectory }}</p>
    <p>
      {{ t("已挂载", "Mounted", "已掛載") }}:
      {{ b.mounted?.name || yn(b.mount.mounted) }} ·
      {{ t("身份已验证", "Verified", "身分已驗證") }}:
      {{ yn(b.mount.verified) }} ·
      {{ t("允许归档", "Archive allowed", "允許歸檔") }}:
      {{ yn(b.archive_allowed) }}
    </p>
    <p>{{ b.problem || b.mount.problem || b.destination.problem }}</p>
    <template v-if="b.kind === 'veracrypt'"
      ><strong
        >{{ t("最新卷", "Latest volume") }}:
        {{ b.selected?.name || "—" }}</strong
      >
      <p v-for="v in b.volumes" :key="v.name">
        #{{ v.number }} · {{ v.name }} · {{ bytes(v.size) }} {{ v.problem }}
      </p></template
    >
  </article>
</template>
