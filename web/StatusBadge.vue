<script setup lang="ts">
import { computed } from "vue";
import { taskStateText } from "./client";
const props = defineProps<{
  state?: string;
  taskError?: string;
  tone?: "success" | "warning" | "error" | "running" | "neutral";
}>();
const color = computed(
  () =>
    props.tone ||
    (props.state === "WAITING_FOR_VOLUME" && props.taskError === "storage"
      ? "error"
      : undefined) ||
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
    ><span class="status-dot" aria-hidden="true"></span
    ><slot>{{ taskStateText(state, taskError) }}</slot></span
  >
</template>
