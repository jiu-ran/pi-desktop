import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  flattenGroups,
  groupAllSessions,
  openBlockedReason,
  sessionProject,
  type AllSessionItem,
} from "../../packages/ui/src/shared/all-sessions.ts";

/**
 * 「全部对话」（跨项目，相当于 CLI 的 /resume --all）的分组与筛选。
 *
 * 界面上是按项目目录分组的一张清单（不再是「全部 / 当前项目」两个范围）：
 * 同一目录的会话收到一组，组内按时间倒序，组之间按最近活跃时间倒序。
 * 这里钉住用户能感知的行为：分组边界、组内/组间顺序、搜索只留命中项并丢掉空组、
 * 同名不同父目录不能合并、目录没了的标出来并拦住打开。
 */

const NOW = 1_700_000_000_000;

function session(partial: Partial<AllSessionItem> & { title: string }): AllSessionItem {
  return {
    id: partial.path ?? `/s/${partial.title}.jsonl`,
    path: partial.path ?? `/s/${partial.title}.jsonl`,
    timestamp: NOW,
    cwd: partial.cwd ?? "C:\\Users\\me\\Desktop\\pi-desktop",
    ...partial,
  } as AllSessionItem;
}

const PI = "C:\\Users\\me\\Desktop\\pi-desktop";
const DESKTOP = "C:\\Users\\me\\Desktop";
const SKILL = "D:\\WorkSpace\\Python\\Skill-env";

const newer = session({ title: "新的对话", cwd: PI, timestamp: NOW });
const older = session({ title: "旧的对话", cwd: PI, timestamp: NOW - 120_000 });
const desktop = session({ title: "深色主题重排", cwd: DESKTOP, timestamp: NOW - 60_000 });
const skill = session({ title: "整理脚本", cwd: SKILL, timestamp: NOW - 300_000 });

// 项目名 / 上级目录
assert.equal(sessionProject(newer), "pi-desktop", "项目名取 cwd 末段");
assert.equal(sessionProject(session({ title: "x", cwd: "C:/work/a", project: "显式项目名" })), "显式项目名", "有 project 字段就用它");
assert.equal(sessionProject(session({ title: "y", cwd: "" })), "未记录目录", "没有 cwd 时给兜底名字");

// 分组：同一目录收到一组，组内时间倒序
{
  const groups = groupAllSessions([older, desktop, newer, skill]);
  assert.deepEqual(
    groups.map((group) => group.project),
    ["pi-desktop", "Desktop", "Skill-env"],
    "组之间按最近活跃时间倒序",
  );
  assert.deepEqual(
    groups[0]!.items.map((item) => item.title),
    ["新的对话", "旧的对话"],
    "组内按时间倒序",
  );
  assert.equal(groups[0]!.latest, NOW, "组的 latest 取组里最新一条");
  assert.equal(groups[0]!.cwd, PI, "组上保留完整目录，供鼠标悬浮看路径");
  assert.deepEqual(flattenGroups(groups).map((item) => item.title), ["新的对话", "旧的对话", "深色主题重排", "整理脚本"], "摊平顺序要和界面一致（键盘上下键走这个顺序）");
}

// 大小写 / 分隔符不同的同一个目录要合并（Windows 上很常见）
{
  const groups = groupAllSessions([session({ title: "a", cwd: "C:\\Work\\Repo", timestamp: NOW }), session({ title: "b", cwd: "c:/work/repo", timestamp: NOW - 1000 })]);
  assert.equal(groups.length, 1, "同一个目录的两种写法要合并成一组");
  assert.equal(groups[0]!.items.length, 2);
}

// 同名但父目录不同的项目不能合并
{
  const groups = groupAllSessions([
    session({ title: "a", cwd: "C:\\Users\\me\\Temp\\demo", timestamp: NOW }),
    session({ title: "b", cwd: "D:\\work\\demo", timestamp: NOW - 1000 }),
  ]);
  assert.equal(groups.length, 2, "同名不同目录是两个项目");
  assert.deepEqual(groups.map((group) => group.project), ["demo", "demo"]);
  // 组头只显示目录名，同名项目靠悬浮提示里的完整路径区分
  assert.deepEqual(groups.map((group) => group.cwd), ["C:\\Users\\me\\Temp\\demo", "D:\\work\\demo"]);
}

// 搜索：只留命中项，空组整组不出现，组间顺序按命中项重排
{
  assert.deepEqual(
    groupAllSessions([older, desktop, newer, skill], { query: "skill" }).map((group) => group.project),
    ["Skill-env"],
    "只有命中的分组留下",
  );
  const filtered = groupAllSessions([older, desktop, newer, skill], { query: "旧" });
  assert.equal(filtered.length, 1, "只命中一条时只留一个组");
  assert.deepEqual(filtered[0]!.items.map((item) => item.title), ["旧的对话"]);
  assert.equal(filtered[0]!.latest, older.timestamp, "latest 跟着命中项走，组顺序不会用未命中项的时间");
  // 多关键词要同时命中
  assert.equal(groupAllSessions([older, desktop, newer, skill], { query: "旧 对话" }).length, 1);
  assert.equal(groupAllSessions([older, desktop, newer, skill], { query: "旧 不存在" }).length, 0);
  // 大小写 / 分隔符不敏感
  assert.equal(groupAllSessions([newer], { query: "PI-DESKTOP" }).length, 1, "搜索不区分大小写");
  assert.equal(groupAllSessions([newer], { query: "desktop/pi-desktop" }).length, 1, "路径用 / 也能命中");
  // 空白搜索等于不过滤
  assert.equal(flattenGroups(groupAllSessions([older, desktop], { query: "   " })).length, 2);
}

// 目录不存在的标记跟着组走
{
  const groups = groupAllSessions([
    session({ title: "还在", cwd: PI }),
    session({ title: "没了", cwd: "C:\\Users\\me\\Temp\\gone", missing: true }),
  ]);
  assert.equal(groups.find((group) => group.project === "gone")!.missing, true, "组里任一条标了 missing，组头就要提示");
  assert.equal(groups.find((group) => group.project === "pi-desktop")!.missing, false);
}

// 排序稳定性：同一时刻按项目名，再按路径，避免每次打开顺序都变
{
  const groups = groupAllSessions([
    session({ title: "b", cwd: "C:\\b" }),
    session({ title: "a", cwd: "C:\\a" }),
  ]);
  assert.deepEqual(groups.map((group) => group.project), ["a", "b"], "同时间按项目名稳定排序");
  const items = groupAllSessions([
    session({ title: "同名", path: "/b.jsonl", cwd: PI }),
    session({ title: "同名", path: "/a.jsonl", cwd: PI }),
  ])[0]!.items;
  assert.deepEqual(items.map((item) => item.path), ["/a.jsonl", "/b.jsonl"], "组内同分同时间按路径稳定排序");
}

// 打开前的拦截
{
  assert.equal(openBlockedReason(newer), "", "正常会话可以直接打开");
  assert.match(openBlockedReason(session({ title: "x", missing: true })), /项目目录已不存在/, "项目目录没了要拦住");
  assert.match(openBlockedReason(session({ title: "y", cwd: "" })), /没有记录项目目录/, "没有 cwd 要拦住");
  assert.notEqual(openBlockedReason(undefined), "", "没选中时给出理由");
}

/**
 * 跨项目打开一条会话后，左栏要真的把「那个目录 + 那条会话」显示出来。
 *
 * 两个坑都在侧栏这一侧，光靠上面的纯函数测不到：
 * - 用户之前把这个项目折叠过 → 只看到目录名，看不到会话；
 * - 项目多的时候，新项目排在列表下面 → 视口里根本没有它。
 * 这里扫源码钉住 revealActive：先展开（写回 collapsed），再等当前行出现后滚进可视区。
 */
{
  const sidebar = readFileSync(new URL("../../packages/ui/src/components/sidebar/LeftSidebar.vue", import.meta.url), "utf8");
  assert.match(sidebar, /async function revealActive/, "侧栏要有 revealActive：切项目 / 会话后把当前项露出来");
  assert.match(sidebar, /collapsed\[key\] = false/, "打开别的项目的会话时，要把它那一组展开");
  assert.match(sidebar, /\.task-row\.active/, "要知道哪一行是当前会话");
  assert.match(sidebar, /scrollIntoView\(\{ block: "nearest" \}\)/, "当前行不在视口里时要滚进来");
  assert.match(
    sidebar,
    /watch\(\s*\(\) => \[state\.activeCwd, workbench\.active\.value\?\.sessionFile\]/,
    "切换项目 / 会话时触发（含从「全部对话」跳过去的情况）",
  );
}

/**
 * 组头只放「目录名」，路径靠悬浮看 —— 路径常显会把每个组头拉得很长，
 * 而且和下面的会话标题挤在同一层，两层分不开。
 *
 * 同时钉住两层的视觉区别：组头有分隔线（是「一节」），会话行缩进（是「内容」）。
 */
{
  const here = new URL("../../packages/ui/src/", import.meta.url);
  const vue = readFileSync(new URL("components/overlays/AllSessions.vue", here), "utf8");
  const css = readFileSync(new URL("styles/components.css", here), "utf8");
  assert.match(
    vue,
    /@mouseenter="hoverPath\(group\.cwd \|\| group\.project\)"/,
    "指针停在目录上时底部显示路径",
  );
  assert.match(
    vue,
    /@mouseenter="cursor = indexOf\(item\); hoverPath\(item\.cwd \|\| group\.cwd\)"/,
    "指针停在会话行上时也显示这条会话的目录",
  );
  assert.match(vue, /function hoverPath\(cwd: string\): void \{\s*if \(cwd\) revealPath\.value = cwd;/, "悬浮就直接显示，不用等（注意 \s 而不是 \n：仓库检出是 CRLF）");
  assert.match(vue, /\{\{ revealPath \|\| "按项目目录分组/, "路径展示在底部提示条里，不弹浮层盖住列表");
  assert.ok(!/all-sessions-path/.test(vue), "组头不该再常显目录路径");
  assert.ok(!/\.all-sessions-path\b/.test(css), "移除的路径样式不要留在 CSS 里");
  assert.match(css, /\.all-sessions-hint\.path/, "提示条换成路径时的样式要跟着在");
  const head = css.match(/\.all-sessions-group-head\s*\{([^}]*)\}/);
  assert.ok(head, "要有 .all-sessions-group-head 样式");
  assert.match(head[1]!, /border-bottom: 1px solid var\(--line\)/, "组头要有一条分隔线，把目录和会话分成两层");
  const item = css.match(/\.all-sessions-item\s*\{([^}]*)\}/);
  assert.ok(item, "要有 .all-sessions-item 样式");
  assert.match(item[1]!, /padding-left: 20px/, "会话行要缩进，看得出从属于上面的目录");
}

/**
 * 浮层里要能直接删会话、在某个目录下开新会话 —— 这两个动作以前只能回左栏做。
 * 删除走宿主 DeleteSession（移入回收站），和左栏右键删除是同一条路；
 * 新建要先把那个项目打开，再走 workbench.newSession()。
 */
{
  const here = new URL("../../packages/ui/src/", import.meta.url);
  const vue = readFileSync(new URL("components/overlays/AllSessions.vue", here), "utf8");
  const css = readFileSync(new URL("styles/components.css", here), "utf8");
  assert.match(vue, /@click\.stop="removeSession\(item\)"/, "会话行要有删除按钮");
  assert.match(vue, /await askConfirm\(\{/, "删除前要先确认（文件移入回收站）");
  assert.match(vue, /workbench\.deleteSession\(item\.cwd, item\.path\)/, "删除要走宿主 DeleteSession");
  assert.match(vue, /event\.key === "Delete"/, "Del 键也能删当前会话");
  assert.match(vue, /@click\.stop="newSessionIn\(group\)"/, "目录行要有「在这里新建会话」");
  assert.match(
    vue,
    /await workbench\.open\(group\.cwd\);[\s\S]{0,60}await workbench\.newSession\(\);/,
    "新建会话要先打开那个项目再新开",
  );
  assert.match(vue, /if \(sidebarUi\.confirm \|\| sidebarUi\.prompt \|\| sidebarUi\.menu\) return;/, "确认框开着时别把浮层也 Esc 掉");
  assert.match(css, /\.all-sessions-remove \{[\s\S]*?opacity: 0;/, "删除按钮默认藏着，悬浮才出现");
  assert.match(css, /\.all-sessions-item:hover \.all-sessions-remove/, "悬浮会话行才露出删除按钮");
  assert.match(css, /\.all-sessions-item\.active \.all-sessions-remove/, "键盘选中的那一行也常显删除按钮");
  assert.match(css, /\.all-sessions-group-head:hover \.all-sessions-new/, "悬浮目录行才露出新建按钮");
}

/**
 * 从浮层里弹确认框（删除会话）时，确认框必须压在浮层上面。
 * 两者原来都是 z-index: 100，靠 DOM 顺序决定谁在上面；「全部对话」挂在
 * TaskOverlays 之后，于是确认框被压在下面、按钮点不到。
 */
{
  const uiRoot = new URL("../../packages/ui/src/", import.meta.url);
  const css = readFileSync(new URL("styles/components.css", uiRoot), "utf8");
  const backdrop = css.match(/\.modal-backdrop\s*\{([^}]*)\}/);
  assert.ok(backdrop, "要有 .modal-backdrop 样式");
  const z = Number(backdrop[1]!.match(/z-index:\s*(\d+)/)?.[1]);
  const overlayZ = Number(css.match(/\.overlay\s*\{[\s\S]*?z-index:\s*(\d+)/)?.[1]);
  const settingsZ = Number(readFileSync(new URL("styles/settings.css", uiRoot), "utf8").match(/\.settings-overlay\s*\{[\s\S]*?z-index:\s*(\d+)/)?.[1]);
  assert.ok(z > overlayZ, `确认框（${z}）要压在浮层（${overlayZ}）上面`);
  assert.ok(z > settingsZ, `确认框（${z}）要压在设置页（${settingsZ}）上面`);
}
