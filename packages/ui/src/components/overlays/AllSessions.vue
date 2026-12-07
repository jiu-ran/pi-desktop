<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useKernel } from "../../kernel/use-kernel.ts";
import { icons, relativeTime } from "../../shared/util.ts";
import {
  flattenGroups,
  groupAllSessions,
  openBlockedReason,
  type AllSessionItem,
} from "../../shared/all-sessions.ts";
import { allSessionsState, closeAllSessions } from "../../services/all-sessions.ts";

const { workbench, bus } = useKernel();
const input = ref<HTMLInputElement | null>(null);
const query = ref("");
const cursor = ref(0);
const loading = ref(false);
const error = ref("");
const items = ref<AllSessionItem[]>([]);
let loadingToken = 0;

/**
 * 目录的完整路径只在「停留」在目录上时露出来，展示在底部提示条里。
 * 不弹浮层：浮层要盖在列表上，盖住的正好是这一组的第一条会话；
 * 底部是常驻的信息位，不遮内容也不会把行挤动。
 */
const HOVER_PATH_DELAY = 500;
const revealPath = ref("");
let revealTimer = 0;

function hoverGroup(cwd: string): void {
  clearTimeout(revealTimer);
  if (!cwd) return;
  revealTimer = window.setTimeout(() => {
    revealTimer = 0;
    revealPath.value = cwd;
  }, HOVER_PATH_DELAY);
}

function leaveGroup(): void {
  clearTimeout(revealTimer);
  revealTimer = 0;
  revealPath.value = "";
}

/** 按目录分组：同一条会话只属于它自己的项目目录 */
const groups = computed(() => groupAllSessions(items.value, { query: query.value }));
/** 键盘上下键按界面顺序走，要跨分组 */
const flat = computed(() => flattenGroups(groups.value));
const activeItem = computed(() => flat.value[cursor.value]);
const activePath = computed(() => activeItem.value?.path ?? "");

async function load(): Promise<void> {
  const token = (loadingToken += 1);
  loading.value = true;
  error.value = "";
  try {
    const result = await workbench.allSessions(500);
    if (token !== loadingToken) return;
    items.value = Array.isArray(result) ? result : [];
    cursor.value = 0;
  } catch (cause: any) {
    if (token !== loadingToken) return;
    items.value = [];
    error.value = cause?.message ?? String(cause);
  } finally {
    if (token === loadingToken) loading.value = false;
  }
}

function close(): void {
  loadingToken += 1;
  loading.value = false;
  closeAllSessions();
}

async function openSession(item: AllSessionItem | undefined): Promise<void> {
  const blocked = openBlockedReason(item);
  if (blocked) {
    bus.emit("notify", { level: "warn", text: blocked });
    return;
  }
  const target = item!;
  close();
  try {
    // 目标在别的项目里时要先把那个项目打开：openSession 内部会先 open(cwd) 再切会话
    await workbench.openSession(target.cwd!, target.path);
  } catch (cause: any) {
    bus.emit("notify", { level: "error", text: cause?.message ?? String(cause) });
  }
}

function indexOf(item: AllSessionItem): number {
  return flat.value.indexOf(item);
}

function onKey(event: KeyboardEvent): void {
  if (!allSessionsState.open) return;
  if (event.key === "Escape") {
    event.preventDefault();
    close();
    return;
  }
  if (!flat.value.length) return;
  if (event.key === "ArrowDown") {
    event.preventDefault();
    cursor.value = (cursor.value + 1) % flat.value.length;
  } else if (event.key === "ArrowUp") {
    event.preventDefault();
    cursor.value = (cursor.value - 1 + flat.value.length) % flat.value.length;
  } else if (event.key === "Enter") {
    event.preventDefault();
    void openSession(activeItem.value);
  }
}

watch(
  () => allSessionsState.open,
  (open) => {
    if (!open) return;
    query.value = "";
    cursor.value = 0;
    void load();
    void nextTick(() => input.value?.focus());
  },
);

watch(query, () => {
  cursor.value = 0;
});

onMounted(() => window.addEventListener("keydown", onKey));
onBeforeUnmount(() => {
  window.removeEventListener("keydown", onKey);
  clearTimeout(revealTimer);
});
</script>

<template>
  <div v-if="allSessionsState.open" class="overlay" @mousedown.self="close">
    <div class="palette quick-open all-sessions" role="dialog" aria-label="全部对话">
      <div class="all-sessions-search">
        <input
          ref="input"
          v-model="query"
          placeholder="搜索全部对话：标题、项目名或路径…"
          spellcheck="false"
          aria-label="搜索全部对话"
        />
        <button type="button" class="all-sessions-refresh" title="重新扫描（宿主有 3 秒缓存）" @click="load">
          <span v-html="icons.refresh" />
        </button>
      </div>

      <div v-if="loading" class="quick-open-state"><span class="mini-spinner" />正在读取全部对话…</div>
      <div v-else-if="error" class="quick-open-state">读取失败：{{ error }}</div>
      <div class="palette-list quick-open-list all-sessions-list">
        <section v-for="group in groups" :key="group.key" class="all-sessions-group">
          <header
            class="all-sessions-group-head"
            @mouseenter="hoverGroup(group.cwd || group.project)"
            @mouseleave="leaveGroup"
          >
            <span class="all-sessions-folder" v-html="icons.folder" />
            <span class="all-sessions-project">{{ group.project }}</span>
            <span v-if="group.missing" class="all-sessions-tag missing">目录已不存在</span>
            <span class="all-sessions-count">{{ group.items.length }}</span>
          </header>
          <button
            v-for="item in group.items"
            :key="item.path"
            type="button"
            class="palette-item quick-open-item all-sessions-item"
            :class="{ active: item.path === activePath, missing: item.missing }"
            @mouseenter="cursor = indexOf(item)"
            @click="openSession(item)"
          >
            <span class="all-sessions-title">{{ item.title }}</span>
            <span v-if="item.quoted" class="all-sessions-tag">引用</span>
            <span class="all-sessions-time">{{ relativeTime(item.timestamp) }}</span>
          </button>
        </section>
        <p v-if="!loading && !flat.length" class="quick-open-state">
          <template v-if="query.trim()">没有匹配「{{ query.trim() }}」的对话</template>
          <template v-else>本机还没有任何 Pi 对话</template>
        </p>
      </div>

      <footer class="quick-open-foot">
        <span class="all-sessions-hint" :class="{ path: revealPath }">
          {{ revealPath || "按项目目录分组，打开时自动切到它所在的项目" }}
        </span>
        <span><kbd>↑</kbd><kbd>↓</kbd> 选择 · <kbd>Enter</kbd> 打开 · <kbd>Esc</kbd> 关闭</span>
      </footer>
    </div>
  </div>
</template>
