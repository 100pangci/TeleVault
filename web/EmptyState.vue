<script setup lang="ts">
import { Inbox } from "lucide-vue-next";
defineProps<{ title: string; description?: string }>();
</script>
<template>
  <div class="empty-state">
    <Inbox aria-hidden="true" /><strong>{{ title }}</strong>
    <p v-if="description">{{ description }}</p>
    <slot />
  </div>
</template>
