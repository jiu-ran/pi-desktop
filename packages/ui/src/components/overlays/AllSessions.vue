<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from "vue";
import { useKernel } from "../../kernel/use-kernel.ts";
import { icons, relativeTime } from "../../shared/util.ts";
import {
  flattenGroups,
  groupAllSessions,
  openBlockedReason,
  type AllSessionGroup,
  type AllSessionItem,
} from "../../shared/all-sessions.ts";
import { allSessionsState, closeAllSessions } from "../../services/all-sessions.ts";
import { askConfirm, sidebarUi } from "../sidebar/ui.ts";

const { workbench, bus } = useKernel();
const input = ref<HTMLInputElement | null>(null);
const query = ref("");
const cursor = ref(0);
const loading = ref(false);
const error = ref("");
const items = ref<AllSessionItem[]>([]);
let loadingToken = 0;

/**
 * 指针停在目录或某条会话上时，把这条会话的完整目录显示在底部提示条里。
 *
 * 放在底部而不是浮层：浮层要盖在列表上，盖住的正好是这一组的第一条会话；
 * 底部是常驻的信息位，不遮内容也不会把行挤动。
 */
const revealPath = ref("");

function hoverPath(cwd: string): void {
  if (cwd) revealPath.value = cwd;
}

function leavePath(): void {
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

function notify(level: "info" | "warn" | "error", text: string): void {
  bus.emit("notify", { level, text });
}

/** 这个任务是不是正在跑：正在跑的会话文件不能删，宿主那边的 Pi 还在往里面写 */
function isBusy(item: AllSessionItem): boolean {
  const ws = workbench.workspaces.get(item.cwd ?? "");
  return Boolean(ws?.isSessionStreaming?.(item.path) || ws?.isSessionCompacting?.(item.path));
}

/**
 * 删除一条会话：文件移入回收站，和左栏右键删除是同一条路（都走 Host.DeleteSession），
 * 宿主那边同时会让「全部对话」的 3 秒缓存失效，所以重新 scan 一次就是最新的。
 */
async function removeSession(item: AllSessionItem | undefined): Promise<void> {
  if (!item) return;
  if (!item.cwd) {
    notify("warn", "这条会话没有记录所属目录，只能去左栏删");
    return;
  }
  if (isBusy(item)) {
    notify("warn", "这个任务正在运行，先停止再删除");
    return;
  }
  const ok = await askConfirm({
    title: "删除这个对话？",
    message: `「${item.title}」的会话文件会移入回收站，可以从回收站恢复。`,
    confirmLabel: "删除",
    danger: true,
  });
  if (!ok) return;
  const at = indexOf(item);
  try {
    await workbench.deleteSession(item.cwd, item.path);
    notify("info", "已移入回收站");
    leavePath();
    await load();
    cursor.value = Math.max(0, Math.min(at, flat.value.length - 1));
  } catch (cause: any) {
    notify("error", cause?.message ?? String(cause));
  }
}

/** 直接在某个项目目录下开一条新会话：先把这个项目打开，再新开会话 */
async function newSessionIn(group: AllSessionGroup): Promise<void> {
  if (group.missing) {
    notify("warn", "这个目录已经不存在了，先建好目录再开新会话");
    return;
  }
  close();
  try {
    await workbench.open(group.cwd);
    await workbench.newSession();
  } catch (cause: any) {
    notify("error", cause?.message ?? String(cause));
  }
}

function indexOf(item: AllSessionItem): number {
  return flat.value.indexOf(item);
}

function onKey(event: KeyboardEvent): void {
  if (!allSessionsState.open) return;
  // 删除确认框 / 重命名输入框开着时，按键归它们处理，别顺手把浮层也关了
  if (sidebarUi.confirm || sidebarUi.prompt || sidebarUi.menu) return;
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
  } else if (event.key === "Delete") {
    event.preventDefault();
    void removeSession(activeItem.value);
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
      <div class="palette-list quick-open-list all-sessions-list" role="listbox" aria-label="全部对话">
        <section v-for="group in groups" :key="group.key" class="all-sessions-group">
          <header
            class="all-sessions-group-head"
            @mouseenter="hoverPath(group.cwd || group.project)"
            @mouseleave="leavePath"
          >
            <span class="all-sessions-folder" v-html="icons.folder" />
            <span class="all-sessions-project">{{ group.project }}</span>
            <span v-if="group.missing" class="all-sessions-tag missing">目录已不存在</span>
            <button
              type="button"
              class="all-sessions-new"
              :class="{ missing: group.missing }"
              aria-label="在这个目录下新建会话"
              title="在这个目录下新建会话"
              @click.stop="newSessionIn(group)"
            >
              <span v-html="icons.plus" />
            </button>
            <span class="all-sessions-count">{{ group.items.length }}</span>
          </header>
          <div
            v-for="item in group.items"
            :key="item.path"
            class="palette-item quick-open-item all-sessions-item"
            :class="{ active: item.path === activePath, missing: item.missing }"
            role="option"
            :aria-selected="item.path === activePath"
            @mouseenter="cursor = indexOf(item); hoverPath(item.cwd || group.cwd)"
            @mouseleave="leavePath"
            @click="openSession(item)"
          >
            <span class="all-sessions-title">{{ item.title }}</span>
            <span v-if="item.quoted" class="all-sessions-tag">引用</span>
            <span class="all-sessions-time">{{ relativeTime(item.timestamp) }}</span>
            <button
              type="button"
              class="all-sessions-remove"
              aria-label="删除这个对话"
              title="删除（移入回收站）"
              @click.stop="removeSession(item)"
            >
              <span v-html="icons.trash" />
            </button>
          </div>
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
        <span><kbd>↑</kbd><kbd>↓</kbd> 选择 · <kbd>Enter</kbd> 打开 · <kbd>Del</kbd> 删除 · <kbd>Esc</kbd> 关闭</span>
      </footer>
    </div>
  </div>
</template>
