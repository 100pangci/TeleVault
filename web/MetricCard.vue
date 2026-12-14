<script setup lang="ts">
import type { Component } from "vue";
defineProps<{
  icon: Component;
  label: string;
  value: string | number;
  featured?: boolean;
}>();
</script>
<template>
  <article class="metric-card" :class="{ featured }">
    <div class="metric-label">
      <span class="metric-icon"
        ><component :is="icon" aria-hidden="true"
      /></span>
      <span>{{ label }}</span>
    </div>
    <div class="metric-value">{{ value }}</div>
    <slot />
  </article>
</template>
