<script setup lang="ts">
import { ref, nextTick, onMounted, onUnmounted } from "vue";
import {
  Vault,
  Menu,
  X,
  LogOut,
  Languages,
  Moon,
  Sun,
  Monitor,
  PanelLeftClose,
  PanelLeftOpen,
} from "lucide-vue-next";
import type { Component } from "vue";
import { lang, t, csrf, api, run, busy } from "./client";
import { theme } from "./theme";
import SelectField from "./SelectField.vue";
defineProps<{
  page: number;
  steps: string[];
  icons: Component[];
  groups: { name: string; pages: number[] }[];
  authenticated: boolean;
}>();
const emit = defineEmits<{ navigate: [page: number] }>();
const media = matchMedia("(max-width: 760px)");
const mobile = ref(media.matches),
  drawer = ref(false),
  collapsed = ref(false);
const menuButton = ref<HTMLButtonElement>(),
  nav = ref<HTMLElement>();
function sync() {
  mobile.value = media.matches;
  drawer.value = false;
}
onMounted(() => media.addEventListener("change", sync));
onUnmounted(() => media.removeEventListener("change", sync));
async function toggleDrawer() {
  drawer.value = !drawer.value;
  await nextTick();
  if (drawer.value)
    nav.value
      ?.querySelector<HTMLButtonElement>('[aria-current="page"]')
      ?.focus();
  else menuButton.value?.focus();
}
function navigate(n: number) {
  drawer.value = false;
  emit("navigate", n);
  nextTick(() =>
    document.getElementById("page-title")?.focus({ preventScroll: true }),
  );
}
</script>
<template>
  <div
    class="app-shell"
    :class="{ 'shell-collapsed': collapsed && !mobile }"
    @keydown.esc="drawer && toggleDrawer()"
  >
    <header class="app-bar">
      <div class="brand">
        <div class="brand-mark"><Vault aria-hidden="true" /></div>
        <span>TeleVault</span>
      </div>
      <div class="bar-actions">
        <div class="bar-controls" :inert="drawer || undefined">
          <SelectField
            v-model="lang"
            toolbar
            label="Language"
            :options="[
              { value: 'zh-CN', label: '简体中文' },
              { value: 'zh-TW', label: '繁體中文' },
              { value: 'en', label: 'English' },
            ]"
          >
            <template #icon><Languages aria-hidden="true" /></template>
          </SelectField>
          <SelectField
            v-model="theme"
            toolbar
            :label="t('主题', 'Theme', '主題')"
            :options="[
              { value: 'system', label: t('跟随系统', 'System', '跟隨系統') },
              { value: 'light', label: t('浅色', 'Light', '淺色') },
              { value: 'dark', label: t('深色', 'Dark', '深色') },
            ]"
          >
            <template #icon>
              <component
                :is="
                  theme === 'light' ? Sun : theme === 'dark' ? Moon : Monitor
                "
                aria-hidden="true"
              />
            </template>
          </SelectField>
          <button
            v-if="authenticated"
            class="icon-button plain"
            aria-label="Logout"
            :title="t('退出登录', 'Logout', '登出')"
            :disabled="busy"
            @click="
              run(async () => {
                await api('logout');
                csrf = '';
              }, $event)
            "
          >
            <LogOut aria-hidden="true" />
          </button>
        </div>
        <button
          v-if="authenticated"
          ref="menuButton"
          class="mobile-menu icon-button plain"
          aria-label="Menu"
          :title="
            drawer
              ? t('关闭导航', 'Close navigation', '關閉導覽')
              : t('打开导航', 'Open navigation', '開啟導覽')
          "
          aria-controls="navigation"
          :aria-expanded="drawer"
          @click="toggleDrawer"
        >
          <component :is="drawer ? X : Menu" aria-hidden="true" />
        </button>
      </div>
    </header>
    <template v-if="authenticated">
      <Transition name="fade"
        ><button
          v-if="drawer"
          class="drawer-scrim"
          :aria-label="t('关闭导航', 'Close navigation', '關閉導覽')"
          @click="toggleDrawer"
        ></button
      ></Transition>
      <nav
        ref="nav"
        :inert="(mobile && !drawer) || undefined"
        id="navigation"
        class="sidebar"
        :class="{ 'drawer-open': drawer }"
        :aria-label="t('主导航', 'Main navigation', '主導覽')"
      >
        <div class="sidebar-top">
          <button
            v-if="!mobile"
            class="plain icon-button"
            :aria-label="
              collapsed
                ? t('展开导航', 'Expand navigation', '展開導覽')
                : t('折叠导航', 'Collapse navigation', '摺疊導覽')
            "
            @click="collapsed = !collapsed"
          >
            <component
              :is="collapsed ? PanelLeftOpen : PanelLeftClose"
              aria-hidden="true"
            />
          </button>
          <span class="eyebrow">{{ t("控制台", "Console", "控制台") }}</span>
        </div>
        <div v-for="group in groups" :key="group.name" class="nav-group">
          <div class="nav-group-title">{{ group.name }}</div>
          <button
            v-for="n in group.pages"
            :key="n"
            class="nav-item plain"
            :class="{ selected: page === n }"
            :aria-current="page === n ? 'page' : undefined"
            :aria-label="steps[n]"
            :title="steps[n]"
            @click="navigate(n)"
          >
            <component :is="icons[n]" aria-hidden="true" /><span>{{
              steps[n]
            }}</span>
          </button>
        </div>
        <div class="sidebar-footer">
          <span class="status-dot"></span
          ><span class="sidebar-footer-label">{{
            t("自托管控制台", "Self-hosted console", "自架控制台")
          }}</span>
        </div>
      </nav>
      <main class="main-content" :inert="drawer || undefined"><slot /></main>
    </template>
    <main v-else class="access-area"><slot /></main>
  </div>
</template>
