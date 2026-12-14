<script setup lang="ts">
defineProps<{ label: string; helper?: string; error?: string }>();
</script>
<template>
  <div class="form-field">
    <label class="field-label"
      ><span>{{ label }}</span
      ><slot
    /></label>
    <div v-if="helper || error" class="field-support">
      <small v-if="helper">{{ helper }}</small>
      <small v-if="error" class="problem" role="alert">{{ error }}</small>
    </div>
  </div>
</template>
