<script setup lang="ts">
import { computed } from "vue";
const props = defineProps<{
  state?: string;
  tone?: "success" | "warning" | "error" | "running" | "neutral";
}>();
const color = computed(
  () =>
    props.tone ||
    (["COMPLETED", "approved", "logged_in", "ready"].includes(props.state || "")
      ? "success"
      : ["FAILED", "declined", "offline", "error"].includes(props.state || "")
        ? "error"
        : [
              "CONFIRM",
              "PAUSED",
              "RETRY_WAIT",
              "WAITING_FOR_VOLUME",
              "pending",
              "unverified",
            ].includes(props.state || "")
          ? "warning"
          : [
                "DOWNLOADING",
                "RESOLVING",
                "ARCHIVING",
                "QUEUED",
                "running",
              ].includes(props.state || "")
            ? "running"
            : "neutral"),
);
</script>
<template>
  <span class="status-badge" :class="'status-' + color"
    ><span class="status-dot" aria-hidden="true"></span><slot
  /></span>
</template>
