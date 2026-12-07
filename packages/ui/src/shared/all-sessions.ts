/**
 * 「全部对话」（相当于 CLI 的 /resume --all）的筛选与排序。
 *
 * 界面上是一张跨项目的会话列表：搜索框 + 范围（全部 / 当前项目）+ 时间倒序。
 * 这里只放纯函数，方便在脚本里断言（见 scripts/checks/all-sessions.check.ts）。
 */

export interface AllSessionItem {
  id: string;
  path: string;
  title: string;
  timestamp: number;
  cwd?: string;
  project?: string;
  quoted?: string;
  /** 项目目录已经不存在：能读，但不能切过去 */
  missing?: boolean;
}

export type AllSessionsScope = "all" | "current";

/** 搜索用的归一化：小写 + 统一分隔符，让 `Desktop\pi-desktop` 和 `desktop/pi-desktop` 都能命中。 */
function normalize(value: string): string {
  return value.replace(/\\/g, "/").toLowerCase();
}

/** 项目这一栏显示什么：优先用会话头里的 cwd 末段，其次 Path 里的项目目录名。 */
export function sessionProject(item: AllSessionItem): string {
  if (item.project) return item.project;
  const cwd = (item.cwd ?? "").replace(/\\/g, "/").replace(/\/+$/, "");
  const last = cwd.split("/").filter(Boolean).at(-1);
  return last || "未知项目";
}

/**
 * 项目**上级目录**的紧凑写法：行里已经有项目名了，路径这一栏只用来区分同名项目
 * （`…/jiuran/Temp` vs `…/work/Temp`），所以去掉最后一段、只留两级。
 *
 * 不猜 home 目录（界面拿不到），所以不显示 `~`，只缩短前缀。
 */
export function projectParentPath(cwd?: string): string {
  const parts = (cwd ?? "").replace(/\\/g, "/").split("/").filter(Boolean);
  if (parts.length <= 1) return "";
  const parent = parts.slice(0, -1);
  if (parent.length === 1) return `${parent[0]}/`;
  return `…/${parent.slice(-2).join("/")}`;
}

/**
 * 过滤 + 排序。
 * 多个关键词按「都要命中」处理（跟搜索框的习惯一致）；全体命中标题排前面，
 * 只命中项目或路径的排后面，同档之内按时间倒序。
 */
export function filterAllSessions(
  items: AllSessionItem[],
  options: { query?: string; scope?: AllSessionsScope; currentCwd?: string } = {},
): AllSessionItem[] {
  const scope = options.scope ?? "all";
  const current = normalize(options.currentCwd ?? "");
  const tokens = normalize(options.query ?? "")
    .split(/\s+/)
    .filter(Boolean);

  const scored: Array<{ item: AllSessionItem; score: number }> = [];
  for (const item of items) {
    if (scope === "current") {
      // 当前项目还没打开 / 没有 cwd 时不显示任何东西，而不是把所有会话都当成「当前项目」
      if (!current || normalize(item.cwd ?? "") !== current) continue;
    }
    const title = normalize(item.title);
    const project = normalize(sessionProject(item));
    const path = normalize(item.cwd ?? "");
    if (tokens.length) {
      const haystack = `${title} ${project} ${path}`;
      if (!tokens.every((token) => haystack.includes(token))) continue;
      scored.push({ item, score: scoreItem(title, project, tokens) });
      continue;
    }
    scored.push({ item, score: 0 });
  }

  scored.sort((a, b) => {
    if (a.score !== b.score) return b.score - a.score;
    if (a.item.timestamp !== b.item.timestamp) return b.item.timestamp - a.item.timestamp;
    return a.item.path.localeCompare(b.item.path);
  });
  return scored.map((entry) => entry.item);
}

/** 命中位置越靠前越相关：标题开头 > 标题里 > 项目名 > 路径。 */
function scoreItem(title: string, project: string, tokens: string[]): number {
  const first = tokens[0] ?? "";
  if (!first) return 0;
  if (title.startsWith(first)) return 3;
  if (tokens.every((token) => title.includes(token))) return 2;
  if (tokens.every((token) => project.includes(token))) return 1;
  return 0;
}

/** 范围切换按钮上的计数（`全部 128` / `当前项目 12`）。 */
export function scopeCounts(
  items: AllSessionItem[],
  currentCwd?: string,
): { all: number; current: number } {
  const current = normalize(currentCwd ?? "");
  let matches = 0;
  if (current) {
    for (const item of items) if (normalize(item.cwd ?? "") === current) matches += 1;
  }
  return { all: items.length, current: matches };
}

/** 打开前的拦截理由（返回空串表示可以打开）。 */
export function openBlockedReason(item: AllSessionItem | undefined): string {
  if (!item) return "没有选中对话";
  if (!item.cwd) return "这条对话没有记录项目目录，无法打开";
  if (item.missing) return `项目目录已不存在：${item.cwd}`;
  return "";
}
