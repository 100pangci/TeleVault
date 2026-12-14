<script setup lang="ts">
import { ref, watch, nextTick } from "vue";
import { ShieldAlert } from "lucide-vue-next";
import { confirmation, resolveConfirmation, t } from "./client";
const dialog = ref<HTMLDialogElement>();
watch(confirmation, async (value) => {
  await nextTick();
  if (value && !dialog.value?.open) dialog.value?.showModal();
  else if (!value && dialog.value?.open) dialog.value?.close();
});
</script>
<template>
  <dialog
    ref="dialog"
    class="confirm-dialog"
    aria-labelledby="confirm-title"
    aria-describedby="confirm-description"
    @cancel.prevent="resolveConfirmation(false)"
  >
    <div class="dialog-icon"><ShieldAlert aria-hidden="true" /></div>
    <h2 id="confirm-title">{{ confirmation?.title }}</h2>
    <p id="confirm-description">{{ confirmation?.description }}</p>
    <div class="row dialog-actions">
      <button class="plain" autofocus @click="resolveConfirmation(false)">
        {{ t("取消", "Cancel", "取消") }}
      </button>
      <button class="danger" @click="resolveConfirmation(true)">
        {{ t("确认操作", "Confirm action", "確認操作") }}
      </button>
    </div>
  </dialog>
</template>
