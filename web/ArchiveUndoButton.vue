<script setup lang="ts">
import { ref, watch } from "vue";
import { api, t } from "./client";

const props = defineProps<{ grant: string; awaitingRender: boolean }>();
const emit = defineEmits<{
  ready: [grant: string, until: number, serverNow: number];
  click: [event: MouseEvent];
}>();
const button = ref<HTMLButtonElement>();

// A cached snapshot can replace the request object every two seconds. Track
// only the approval ID and the mounted button, not the identity of the object.
watch(
  [button, () => props.awaitingRender ? props.grant : ""],
  ([el, grant], _, onCleanup) => {
    if (!el || !grant) return;
    let stopped = false;
    let sending = false;
    let visible = false;
    let frame = 0;
    let retry = 0;
    function schedule() {
      cancelAnimationFrame(frame);
      if (stopped || sending || !visible || document.hidden) return;
      // The first callback runs before paint. Wait for a second frame so
      // that Vue's new button has had a chance to appear on screen.
      frame = requestAnimationFrame(() => {
        frame = requestAnimationFrame(acknowledge);
      });
    }
    async function acknowledge() {
      if (stopped || sending || !visible || document.hidden || !el?.isConnected) return;
      const style = getComputedStyle(el);
      if (el.disabled || style.visibility !== "visible" || !el.getClientRects().length) {
        retry = window.setTimeout(schedule, 300);
        return;
      }
      sending = true;
      try {
        const result = await api<{ UndoUntilMS: number; ServerNowMS: number }>(
          "storage_undo_ready",
          { ID: grant },
        );
        if (!stopped) emit("ready", grant, result.UndoUntilMS, result.ServerNowMS);
      } catch {
        sending = false;
        if (!stopped) retry = window.setTimeout(schedule, 1000);
      }
    }
    const observer = new IntersectionObserver(([entry]) => {
      visible = entry.isIntersecting;
      schedule();
    });
    observer.observe(el);
    document.addEventListener("visibilitychange", schedule);
    onCleanup(() => {
      stopped = true;
      observer.disconnect();
      document.removeEventListener("visibilitychange", schedule);
      cancelAnimationFrame(frame);
      window.clearTimeout(retry);
    });
  },
  { flush: "post" },
);
</script>

<template>
  <button ref="button" @click="emit('click', $event)">{{ t("撤销批准", "Undo approval", "撤銷批准") }}</button>
</template>
