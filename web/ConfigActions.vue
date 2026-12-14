<script setup lang="ts">
import { run, t } from "./client";

defineProps<{
  revision: number;
  save?: () => Promise<unknown>;
  advance?: () => Promise<unknown>;
  rollback?: () => Promise<unknown>;
}>();
</script>
<template>
  <div class="row form-actions">
    <button v-if="advance" @click="run(advance, $event)">
      {{ t("保存并继续", "Save & continue", "儲存並繼續") }}
    </button>
    <button
      v-if="save"
      :class="advance ? 'tonal' : ''"
      @click="run(save, $event)"
    >
      {{ t("保存", "Save", "儲存") }}
    </button>
    <span class="spacer"></span><small>v{{ revision }}</small>
    <button v-if="rollback" class="danger" @click="run(rollback, $event)">
      {{ t("回滚配置", "Roll back", "回復設定") }}
    </button>
  </div>
</template>
