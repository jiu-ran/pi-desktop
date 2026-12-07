<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useKernel } from "../../kernel/use-kernel.ts";
import { icons, relativeTime } from "../../shared/util.ts";
import {
  filterAllSessions,
  openBlockedReason,
  scopeCounts,
  sessionProject,
  projectParentPath,
  type AllSessionItem,
  type AllSessionsScope,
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

const currentCwd = computed(() => workbench.active.value?.cwd ?? "");
const scope = computed<AllSessionsScope>({
  get: () => allSessionsState.scope,
  set: (value) => {
    allSessionsState.scope = value;
    cursor.value = 0;
  },
});
const counts = computed(() => scopeCounts(items.value, currentCwd.value));
const list = computed(() =>
  filterAllSessions(items.value, { query: query.value, scope: scope.value, currentCwd: currentCwd.value }),
);
const activeItem = computed(() => list.value[cursor.value]);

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

function onKey(event: KeyboardEvent): void {
  if (!allSessionsState.open) return;
  if (event.key === "Escape") {
    event.preventDefault();
    close();
    return;
  }
  if (event.key === "Tab") {
    // Tab 在「全部 / 当前项目」之间切换，手不用离开键盘
    event.preventDefault();
    scope.value = scope.value === "all" ? "current" : "all";
    return;
  }
  if (!list.value.length) return;
  if (event.key === "ArrowDown") {
    event.preventDefault();
    cursor.value = (cursor.value + 1) % list.value.length;
  } else if (event.key === "ArrowUp") {
    event.preventDefault();
    cursor.value = (cursor.value - 1 + list.value.length) % list.value.length;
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
onBeforeUnmount(() => window.removeEventListener("keydown", onKey));
</script>

<template>
  <div v-if="allSessionsState.open" class="overlay" @mousedown.self="close">
    <div class="palette quick-open all-sessions" role="dialog" aria-label="全部对话">
      <input
        ref="input"
        v-model="query"
        placeholder="搜索全部对话：标题、项目名或路径…"
        spellcheck="false"
        aria-label="搜索全部对话"
      />

      <div class="all-sessions-scope">
        <button
          type="button"
          class="all-sessions-scope-btn"
          :class="{ active: scope === 'all' }"
          @click="scope = 'all'"
        >
          全部<span class="all-sessions-count">{{ counts.all }}</span>
        </button>
        <button
          type="button"
          class="all-sessions-scope-btn"
          :class="{ active: scope === 'current' }"
          :disabled="!counts.current"
          :title="counts.current ? '只看当前打开的项目' : '当前项目还没有对话'"
          @click="scope = 'current'"
        >
          当前项目<span class="all-sessions-count">{{ counts.current }}</span>
        </button>
        <button type="button" class="all-sessions-refresh" title="重新扫描（宿主有 3 秒缓存）" @click="load">
          <span v-html="icons.refresh" />
        </button>
      </div>

      <div v-if="loading" class="quick-open-state"><span class="mini-spinner" />正在读取全部对话…</div>
      <div v-else-if="error" class="quick-open-state">读取失败：{{ error }}</div>
      <div class="palette-list quick-open-list">
        <button
          v-for="(item, index) in list"
          :key="item.path"
          type="button"
          class="palette-item quick-open-item all-sessions-item"
          :class="{ active: index === cursor, missing: item.missing }"
          :title="item.cwd || item.title"
          @mouseenter="cursor = index"
          @click="openSession(item)"
        >
          <span class="all-sessions-title">{{ item.title }}</span>
          <span class="all-sessions-project">{{ sessionProject(item) }}</span>
          <span v-if="item.missing" class="all-sessions-tag missing">目录已不存在</span>
          <span v-else-if="item.quoted" class="all-sessions-tag">引用</span>
          <span class="all-sessions-path">{{ projectParentPath(item.cwd) }}</span>
          <span class="all-sessions-time">{{ relativeTime(item.timestamp) }}</span>
        </button>
        <p v-if="!loading && !list.length" class="quick-open-state">
          <template v-if="query.trim()">没有匹配「{{ query.trim() }}」的对话</template>
          <template v-else-if="scope === 'current'">当前项目还没有对话</template>
          <template v-else>本机还没有任何 Pi 对话</template>
        </p>
      </div>

      <footer class="quick-open-foot">
        <span>跨项目的全部对话，打开时自动切到它所在的项目</span>
        <span>
          <kbd>↑</kbd><kbd>↓</kbd> 选择 · <kbd>Tab</kbd> 切换范围 · <kbd>Enter</kbd> 打开 · <kbd>Esc</kbd> 关闭
        </span>
      </footer>
    </div>
  </div>
</template>
