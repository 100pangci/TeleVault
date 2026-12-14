import { ref, watch } from "vue";

export type Theme = "system" | "light" | "dark";
const stored = localStorage.getItem("theme");
export const theme = ref<Theme>(
  stored === "dark" || stored === "light" ? stored : "system",
);
const system = matchMedia("(prefers-color-scheme: dark)");
function apply() {
  const dark =
    theme.value === "dark" || (theme.value === "system" && system.matches);
  document.documentElement.dataset.theme = dark ? "dark" : "light";
  localStorage.setItem("theme", theme.value);
}
system.addEventListener("change", apply);
watch(theme, apply, { immediate: true });
