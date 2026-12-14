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
    <div class="metric-icon"><component :is="icon" aria-hidden="true" /></div>
    <div class="metric-value">{{ value }}</div>
    <div class="metric-label">{{ label }}</div>
    <slot />
  </article>
</template>
