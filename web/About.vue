<script setup lang="ts">
import { computed } from "vue";
import {
  Vault,
  Github,
  BookOpen,
  ExternalLink,
  Copy,
  Scale,
} from "lucide-vue-next";
import { t, message, failure, type BuildInfo } from "./client";
import StatusBadge from "./StatusBadge.vue";

const props = defineProps<{ build?: BuildInfo }>();
const source = "https://github.com/100pangci/TeleVault";
const revision = computed(() =>
  /^[a-f0-9]{40,64}$/.test(props.build?.Revision || "")
    ? props.build!.Revision
    : "",
);
async function copyBuild() {
  try {
    await navigator.clipboard.writeText(
      [
        "TeleVault " + (props.build?.Version || "—"),
        props.build?.Revision,
        props.build?.Platform,
        props.build?.Go,
      ]
        .filter(Boolean)
        .join("\n"),
    );
    message.value = t("已复制", "Copied", "已複製");
  } catch {
    failure.value = t(
      "无法访问剪贴板",
      "Clipboard unavailable",
      "無法存取剪貼簿",
    );
  }
}
</script>
<template>
  <div class="about-grid">
    <section class="panel about-hero">
      <div class="row about-brand">
        <div class="about-mark"><Vault aria-hidden="true" /></div>
        <div>
          <div class="eyebrow">
            {{
              t(
                "自托管 · 开源",
                "Self-hosted · Open source",
                "自架 · 開放原始碼",
              )
            }}
          </div>
          <h2>TeleVault</h2>
          <p>
            {{
              t(
                "Telegram 媒体下载与安全归档。",
                "Telegram media downloads and verified archives.",
                "Telegram 媒體下載與安全歸檔。",
              )
            }}
          </p>
        </div>
      </div>
      <div class="row about-version">
        <StatusBadge tone="running">{{ build?.Version || "—" }}</StatusBadge>
        <StatusBadge tone="neutral">MPL-2.0</StatusBadge>
        <small v-if="build?.Modified">{{
          t("包含本地改动", "Local modifications", "包含本機變更")
        }}</small>
      </div>
      <div class="about-links about-project-links">
        <a :href="source" target="_blank" rel="noopener noreferrer"
          ><Github aria-hidden="true" />GitHub<ExternalLink aria-hidden="true"
        /></a>
        <a :href="source + '/issues'" target="_blank" rel="noopener noreferrer"
          ><BookOpen aria-hidden="true" />{{
            t("问题反馈", "Issues", "問題回報")
          }}<ExternalLink aria-hidden="true"
        /></a>
        <a
          href="https://hub.docker.com/r/ywpc05/televault/tags"
          target="_blank"
          rel="noopener noreferrer"
          ><ExternalLink aria-hidden="true" />{{
            t("发行版本", "Releases", "發行版本")
          }}</a
        >
      </div>
    </section>
    <section class="panel about-build">
      <div class="row">
        <h2>{{ t("构建信息", "Build information", "建置資訊") }}</h2>
        <span class="spacer"></span>
        <button class="tonal" @click="copyBuild">
          <Copy aria-hidden="true" />{{ t("复制", "Copy", "複製") }}
        </button>
      </div>
      <dl class="about-details">
        <div>
          <dt>{{ t("版本", "Version", "版本") }}</dt>
          <dd data-testid="about-version">{{ build?.Version || "—" }}</dd>
        </div>
        <div>
          <dt>{{ t("源码修订", "Source revision", "原始碼修訂") }}</dt>
          <dd data-testid="about-revision">
            <a
              v-if="revision"
              :href="source + '/commit/' + revision"
              target="_blank"
              rel="noopener noreferrer"
              >{{ revision }}</a><span v-else>{{
              build?.Revision || "—"
            }}</span>
          </dd>
        </div>
        <div>
          <dt>{{ t("运行平台", "Platform", "執行平台") }}</dt>
          <dd>{{ build?.Platform || "—" }}</dd>
        </div>
        <div>
          <dt>Go</dt>
          <dd>{{ build?.Go || "—" }}</dd>
        </div>
      </dl>
    </section>
    <section class="panel about-licenses">
      <div class="about-license-description">
        <h2>
          {{
            t("开源与许可证", "Open source and licenses", "開放原始碼與授權")
          }}
        </h2>
        <p>
          {{
            t(
              "TeleVault 采用 Mozilla Public License 2.0。第三方组件许可证随应用与容器分发。",
              "TeleVault is licensed under the Mozilla Public License 2.0. Third-party notices ship with the application and container.",
              "TeleVault 採用 Mozilla Public License 2.0。第三方元件授權隨應用程式與容器發送。",
            )
          }}
        </p>
        <small
          >Go · SQLite · Vue 3 · TypeScript · Vite · Beer CSS · Lucide</small
        >
      </div>
      <div class="about-links">
        <a
          :href="source + '/blob/main/LICENSE'"
          target="_blank"
          rel="noopener noreferrer"
          ><Scale aria-hidden="true" />MPL-2.0<ExternalLink aria-hidden="true"
        /></a>
        <a href="/licenses.md" target="_blank" rel="noopener noreferrer"
          ><BookOpen aria-hidden="true" />{{
            t(
              "WebUI 许可证（本地）",
              "WebUI notices (local)",
              "WebUI 授權（本機）",
            )
          }}</a
        >
        <a
          :href="source + '/blob/main/THIRD_PARTY.md'"
          target="_blank"
          rel="noopener noreferrer"
          ><BookOpen aria-hidden="true" />{{
            t("第三方许可证", "Third-party notices", "第三方授權")
          }}<ExternalLink aria-hidden="true"
        /></a>
      </div>
    </section>
  </div>
</template>
