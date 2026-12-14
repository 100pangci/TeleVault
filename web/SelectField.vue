<script setup lang="ts" generic="T extends string">
import { computed, nextTick, onBeforeUnmount, ref, useId, watch } from "vue";
import { Check, ChevronDown } from "lucide-vue-next";

const props = defineProps<{
  modelValue: T;
  label: string;
  options: readonly { value: T; label: string }[];
  disabled?: boolean;
  toolbar?: boolean;
}>();
const emit = defineEmits<{
  "update:modelValue": [value: T];
  change: [value: T];
}>();
const trigger = ref<HTMLButtonElement>();
const menu = ref<HTMLElement>();
const opened = ref(false);
const active = ref(-1);
const id = useId();
const optionId = (index: number) => id + "-" + index;
const selected = computed(() =>
  props.options.findIndex((option) => option.value === props.modelValue),
);
const current = computed(
  () => props.options[selected.value]?.label ?? props.modelValue,
);
let search = "";
let lastKey = 0;

function unavailable() {
  return (
    props.disabled ||
    !trigger.value ||
    trigger.value.matches(":disabled") ||
    !props.options.length
  );
}
function position() {
  const button = trigger.value;
  const popup = menu.value;
  if (!opened.value || !button || !popup) return;
  const rect = button.getBoundingClientRect();
  if (rect.bottom <= 0 || rect.top >= window.innerHeight || !rect.width) {
    close();
    return;
  }
  const gutter = 8,
    gap = 4;
  const width = Math.min(
    window.innerWidth - gutter * 2,
    Math.max(rect.width, props.toolbar ? 164 : 132),
  );
  const below = window.innerHeight - rect.bottom - gutter - gap;
  const above = rect.top - gutter - gap;
  const desired = Math.min(288, props.options.length * 44 + 12);
  const up = below < desired && above > below;
  // CSSOM changes are limited to measured geometry, never markup or CSS text.
  popup.style.width = width + "px";
  popup.style.left =
    Math.max(
      gutter,
      Math.min(
        props.toolbar ? rect.right - width : rect.left,
        window.innerWidth - width - gutter,
      ),
    ) + "px";
  popup.style.maxHeight = Math.max(0, Math.min(288, up ? above : below)) + "px";
  popup.style.top = up ? "auto" : rect.bottom + gap + "px";
  popup.style.bottom = up ? window.innerHeight - rect.top + gap + "px" : "auto";
}
function keepActiveVisible() {
  const list = menu.value;
  const item = list?.children[active.value] as HTMLElement | undefined;
  if (!list || !item) return;
  if (item.offsetTop < list.scrollTop) list.scrollTop = item.offsetTop;
  else if (
    item.offsetTop + item.offsetHeight >
    list.scrollTop + list.clientHeight
  )
    list.scrollTop = item.offsetTop + item.offsetHeight - list.clientHeight;
}
function outside(event: PointerEvent) {
  const target = event.target as Node;
  if (!trigger.value?.contains(target) && !menu.value?.contains(target))
    close();
}
function scrolled(event: Event) {
  if (event.target instanceof Node && menu.value?.contains(event.target))
    return;
  position();
}
function close() {
  opened.value = false;
  active.value = -1;
  search = "";
  document.removeEventListener("pointerdown", outside, true);
  window.removeEventListener("scroll", scrolled, true);
  window.removeEventListener("resize", position);
  document.removeEventListener("animationend", position, true);
  document.removeEventListener("transitionend", position, true);
}
async function open(index = Math.max(0, selected.value)) {
  if (unavailable() || opened.value) return;
  active.value = index;
  opened.value = true;
  await nextTick();
  if (!opened.value) return;
  position();
  if (!opened.value) return;
  keepActiveVisible();
  document.addEventListener("pointerdown", outside, true);
  window.addEventListener("scroll", scrolled, true);
  window.addEventListener("resize", position);
  document.addEventListener("animationend", position, true);
  document.addEventListener("transitionend", position, true);
}
function choose(index: number) {
  const option = props.options[index];
  if (!option || unavailable()) return close();
  close();
  trigger.value?.focus({ preventScroll: true });
  if (option.value !== props.modelValue) {
    emit("update:modelValue", option.value);
    emit("change", option.value);
  }
}
function move(index: number) {
  active.value = Math.max(0, Math.min(props.options.length - 1, index));
  nextTick(keepActiveVisible);
}
function keyboard(event: KeyboardEvent) {
  if (unavailable()) return;
  const { key } = event;
  if (key === "Tab") {
    close();
    return;
  }
  if (key === "Escape" && opened.value) {
    event.preventDefault();
    event.stopPropagation();
    close();
    return;
  }
  if (key === "Enter" || key === " ") {
    event.preventDefault();
    if (opened.value) choose(active.value);
    else void open();
    return;
  }
  if (["ArrowDown", "ArrowUp", "Home", "End"].includes(key)) {
    event.preventDefault();
    const last = props.options.length - 1;
    const index =
      key === "Home"
        ? 0
        : key === "End"
          ? last
          : (opened.value ? active.value : Math.max(0, selected.value)) +
            (key === "ArrowDown" ? 1 : -1);
    if (!opened.value) void open(Math.max(0, Math.min(last, index)));
    else move(index);
    return;
  }
  // Localized type-ahead for visible options; no global keyboard listener.
  if (
    key.length === 1 &&
    !event.ctrlKey &&
    !event.metaKey &&
    !event.altKey &&
    !event.isComposing
  ) {
    const now = performance.now();
    search = (now - lastKey < 600 ? search : "") + key.toLocaleLowerCase();
    lastKey = now;
    const index = props.options.findIndex((option) =>
      option.label.toLocaleLowerCase().startsWith(search),
    );
    if (index >= 0) {
      event.preventDefault();
      if (opened.value) move(index);
      else void open(index);
    }
  }
}
watch(
  () => props.disabled,
  (disabled) => {
    if (disabled) close();
  },
);
onBeforeUnmount(close);
</script>

<template>
  <button
    ref="trigger"
    type="button"
    class="select-control"
    :class="{ 'toolbar-select icon-button plain': toolbar }"
    role="combobox"
    :aria-label="label"
    :aria-expanded="opened"
    aria-haspopup="listbox"
    :aria-controls="opened ? id : undefined"
    :aria-activedescendant="
      opened && active >= 0 ? optionId(active) : undefined
    "
    :disabled="disabled || !options.length"
    :aria-description="toolbar ? current : undefined"
    :title="toolbar ? label + ' · ' + current : current"
    @click="opened ? close() : open()"
    @keydown="keyboard"
    @blur="close"
  >
    <slot v-if="toolbar" name="icon" />
    <template v-else>
      <span>{{ current }}</span>
      <ChevronDown aria-hidden="true" />
    </template>
  </button>
  <Teleport to="body">
    <div
      v-if="opened"
      :id="id"
      ref="menu"
      class="select-menu"
      role="listbox"
      :aria-label="label"
    >
      <div
        v-for="(option, index) in options"
        :id="optionId(index)"
        :key="option.value"
        class="select-option"
        :class="{ active: index === active }"
        role="option"
        :aria-selected="option.value === modelValue"
        :data-value="option.value"
        @mousemove="active = index"
        @mousedown.prevent
        @click="choose(index)"
      >
        <span>{{ option.label }}</span>
        <Check v-if="option.value === modelValue" aria-hidden="true" />
      </div>
    </div>
  </Teleport>
</template>
