<script setup lang="ts">
import { computed } from "vue";
const props = defineProps<{ value?: number; max?: number; label: string }>();
const known = computed(
  () =>
    typeof props.value === "number" &&
    Number.isFinite(props.value) &&
    typeof props.max === "number" &&
    props.max > 0,
);
const percent = computed(() =>
  known.value
    ? Math.min(100, Math.max(0, Math.round((props.value! / props.max!) * 100)))
    : 0,
);
</script>
<template>
  <div class="progress-block">
    <progress
      v-if="known"
      class="medium"
      :value="percent"
      max="100"
      :aria-label="label"
    ></progress>
    <div v-else class="progress-unknown" :aria-label="label"></div>
    <small class="progress-caption">{{ known ? percent + "%" : "—" }}</small>
  </div>
</template>
