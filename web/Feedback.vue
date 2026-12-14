<script setup lang="ts">
import { watch } from "vue";
import { CheckCircle2, AlertCircle, X } from "lucide-vue-next";
import { loadingVisible, message, failure, csrf, t, text } from "./client";
let timeout: ReturnType<typeof setTimeout>;
watch(message, (m) => {
  clearTimeout(timeout);
  if (m)
    timeout = setTimeout(() => {
      message.value = "";
    }, 6500);
});
</script>
<template>
  <Teleport to="body">
    <Transition name="fade"
      ><div
        v-if="loadingVisible"
        class="global-loading"
        role="progressbar"
        :aria-label="t('处理中', 'Working', '處理中')"
      >
        <span /></div
    ></Transition>
    <Transition name="toast">
      <div
        v-if="failure || (csrf && message)"
        class="toast-container"
        :class="{ 'toast-error': failure }"
      >
        <component
          :is="failure ? AlertCircle : CheckCircle2"
          aria-hidden="true"
        />
        <div :role="failure ? 'alert' : 'status'">
          {{ failure ? text(failure) : message }}
        </div>
        <button
          class="plain icon-button"
          :aria-label="t('关闭', 'Dismiss', '關閉')"
          @click="
            failure = '';
            message = '';
          "
        >
          <X aria-hidden="true" />
        </button>
      </div>
    </Transition>
  </Teleport>
</template>
