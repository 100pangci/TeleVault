<script setup lang="ts">
import { ref, computed } from "vue";
import { api, run, t, text, labels, bytes, type Task, message } from "./client";
const props = defineProps<{ tasks: Task[] }>();
const link = ref(""),
  filter = ref(""),
  page = ref(0),
  rows = ref<Task[]>([]);
const details = ref<Record<string, Task>>({});
async function detail(id: string) {
  details.value[id] = await api("tasks/detail", { ID: id });
}
const shown = computed(() =>
  filter.value || page.value ? rows.value : props.tasks,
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
}
async function act(op: string, id = "") {
  if (op === "clean" && !confirm(text(op) + " · " + id + "?")) return;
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
    /><button>{{ t("提交任务", "Add task", "提交任務") }}</button>
  </form>
  <div class="row">
    <select aria-label="Filter" v-model="filter" @change="run(() => load(0))">
      <option value="">{{ t("全部状态", "All states", "全部狀態") }}</option>
      <option
        v-for="s in Object.keys(labels()).filter((k) => k === k.toUpperCase())"
        :key="s"
        :value="s"
      >
        {{ text(s) }}
      </option></select
    ><button class="tonal" @click="run(() => load(page))">
      {{ t("刷新", "Refresh", "重新整理") }}
    </button>
  </div>
  <p v-if="!shown?.length">{{ t("暂无任务", "No tasks yet", "暫無任務") }}</p>
  <details
    v-for="j in shown"
    :key="j.id"
    @toggle="
      ($event.target as HTMLDetailsElement).open && run(() => detail(j.id))
    "
  >
    <summary>
      {{ j.source.peer }} / {{ j.source.first }} · {{ text(j.state) }} ·
      {{ bytes(j.bytes) }} / {{ bytes(j.total) }} · {{ bytes(j.speed) }}/s
    </summary>
    <p>
      {{ j.id }} · {{ j.backend }} · ID {{ j.user }} · {{ text("retry") }} ×
      {{ j.attempts }}
    </p>
    <p v-if="j.error" role="alert">{{ text(j.error) }}</p>
    <p v-for="f in details[j.id]?.files" :key="f.name">
      {{ f.name }} · {{ bytes(f.size) }} ·
      {{
        f.cleaned
          ? t("已清理", "Cleaned")
          : f.archived
            ? text("COMPLETED")
            : text("STAGED")
      }}
    </p>
    <div class="row">
      <button
        v-for="op in options(j.state)"
        :key="op"
        class="tonal"
        @click="run(() => act(op, j.id))"
      >
        {{ text(op) }}
      </button>
    </div>
  </details>
  <div class="row">
    <button v-if="page" @click="run(() => load(page - 1))">←</button
    ><button v-if="shown?.length === 100" @click="run(() => load(page + 1))">
      →
    </button>
  </div>
</template>
