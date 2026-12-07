/**
 * 「全部对话」（相当于 CLI 的 /resume --all）的分组与筛选。
 *
 * 界面上是按项目目录分组的一张清单：每个目录一节（标题 + 目录路径 + 条数），
 * 组内按时间倒序，组之间按最近活跃时间倒序。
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

export interface AllSessionGroup {
  /** 归一化后的目录，用来把同一目录的会话收到一起（Windows 大小写 / 分隔符不敏感） */
  key: string;
  cwd: string;
  /** 目录名，分组标题 */
  project: string;
  /** 上级目录，用来区分同名项目 */
  parent: string;
  /** 组里任一会话的项目目录都不存在 */
  missing: boolean;
  /** 组里最新的时间，组之间按它倒序 */
  latest: number;
  items: AllSessionItem[];
}

/** 搜索用的归一化：小写 + 统一分隔符，让 `Desktop\pi-desktop` 和 `desktop/pi-desktop` 都能命中。 */
function normalize(value: string): string {
  return value.replace(/\\/g, "/").toLowerCase();
}

/** 项目这一栏显示什么：优先用会话头里的 cwd 末段，其次 Path 里的项目目录名。 */
export function sessionProject(item: AllSessionItem): string {
  if (item.project) return item.project;
  const cwd = (item.cwd ?? "").replace(/\\/g, "/").replace(/\/+$/, "");
  const last = cwd.split("/").filter(Boolean).at(-1);
  return last || "未记录目录";
}

/**
 * 项目**上级目录**的紧凑写法：标题里已经有项目名了，这一栏只用来区分同名项目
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

/** 一条会话是否命中搜索词：多个关键词要同时命中（标题 / 目录名 / 路径任意处）。 */
function matches(item: AllSessionItem, tokens: string[]): boolean {
  if (!tokens.length) return true;
  const haystack = `${normalize(item.title)} ${normalize(sessionProject(item))} ${normalize(item.cwd ?? "")}`;
  return tokens.every((token) => haystack.includes(token));
}

/**
 * 按目录分组，可带搜索词。
 *
 * 搜索命中的会话才留下，空的分组整组不出现；组内按时间倒序，
 * 组之间按「组里最新一条」的时间倒序 —— 最近动过的项目排在最上面。
 */
export function groupAllSessions(
  items: AllSessionItem[],
  options: { query?: string } = {},
): AllSessionGroup[] {
  const tokens = normalize(options.query ?? "")
    .split(/\s+/)
    .filter(Boolean);
  const groups = new Map<string, AllSessionGroup>();
  for (const item of items) {
    if (!matches(item, tokens)) continue;
    const key = normalize(item.cwd ?? "");
    let group = groups.get(key);
    if (!group) {
      group = {
        key,
        cwd: item.cwd ?? "",
        project: sessionProject(item),
        parent: projectParentPath(item.cwd),
        missing: false,
        latest: 0,
        items: [],
      };
      groups.set(key, group);
    }
    group.items.push(item);
    group.missing = group.missing || Boolean(item.missing);
    group.latest = Math.max(group.latest, item.timestamp);
  }
  const result = [...groups.values()];
  for (const group of result) {
    group.items.sort((a, b) => b.timestamp - a.timestamp || a.path.localeCompare(b.path));
  }
  result.sort((a, b) => b.latest - a.latest || a.project.localeCompare(b.project));
  return result;
}

/** 按界面上的顺序摊平（键盘上下键要跨分组走）。 */
export function flattenGroups(groups: AllSessionGroup[]): AllSessionItem[] {
  return groups.flatMap((group) => group.items);
}

/** 打开前的拦截理由（返回空串表示可以打开）。 */
export function openBlockedReason(item: AllSessionItem | undefined): string {
  if (!item) return "没有选中对话";
  if (!item.cwd) return "这条对话没有记录项目目录，无法打开";
  if (item.missing) return `项目目录已不存在：${item.cwd}`;
  return "";
}
