<script setup lang="ts">
import { ref, watch, computed, useId } from "vue";
import { t } from "./client";
import SelectField from "./SelectField.vue";
import { units, parseCapacity, displayCapacity, type Unit } from "./capacity";
const props = defineProps<{
  label: string;
  modelValue: number;
  exact?: string;
}>();
const emit = defineEmits<{ "update:modelValue": [value: number] }>();
const unit = ref<Unit>("B");
const helperID = useId();
const value = ref(props.exact ?? String(props.modelValue));
const parsed = computed(() => parseCapacity(value.value, unit.value));
const unsafe = computed(
  () =>
    parsed.value === undefined ||
    parsed.value > BigInt(Number.MAX_SAFE_INTEGER),
);
watch(
  () => [props.modelValue, props.exact] as const,
  ([n, exact], previous) => {
    // A local input update must not reformat while the user is typing.
    if (
      previous &&
      exact === previous[1] &&
      (parsed.value === undefined ||
        Number(parsed.value) === n ||
        Number.isNaN(n))
    )
      return;
    if (exact && /^\d+$/.test(exact))
      value.value = displayCapacity(BigInt(exact), unit.value);
    else if (Number.isSafeInteger(n))
      value.value = displayCapacity(BigInt(n), unit.value);
  },
);
function update() {
  emit("update:modelValue", unsafe.value ? NaN : Number(parsed.value));
}
const unitOptions = units.map((value) => ({ value, label: value }));
const error = computed(() =>
  unsafe.value
    ? t(
        "请输入可精确表示的整数字节值",
        "Enter an exactly representable integer byte value",
        "請輸入可精確表示的整數位元組值",
      )
    : "",
);
function changeUnit(next: Unit) {
  const amount = parsed.value;
  if (amount === undefined) return;
  unit.value = next;
  value.value = displayCapacity(amount, unit.value);
  update();
}
</script>
<template>
  <div class="form-field capacity-field">
    <label class="field-label">
      <span>{{ label }} ({{ unit }})</span>
      <input
        v-model="value"
        inputmode="decimal"
        :aria-invalid="unsafe"
        :aria-describedby="unsafe ? helperID : undefined"
        @input="update"
      />
    </label>
    <SelectField
      :label="label + ' · ' + t('单位', 'Unit', '單位')"
      :model-value="unit"
      :options="unitOptions"
      @change="changeUnit"
    />
    <small v-if="unsafe" :id="helperID" class="field-support problem">{{
      error
    }}</small>
  </div>
</template>
