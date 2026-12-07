import { reactive } from "vue";

/**
 * 「全部对话」浮层的全局开关（相当于 CLI 的 /resume --all）。
 *
 * 打开成本不低（要扫 ~/.pi/agent/sessions 下所有项目目录），所以只在浮层打开时拉一次，
 * 关闭后不保留列表；宿主侧还有 3 秒缓存，反复开关不会重复扫盘。
 */
export const allSessionsState = reactive({
  open: false,
});

export function openAllSessions(): void {
  allSessionsState.open = true;
}

export function closeAllSessions(): void {
  allSessionsState.open = false;
}
