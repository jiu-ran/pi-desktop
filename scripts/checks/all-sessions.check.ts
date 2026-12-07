import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  flattenGroups,
  groupAllSessions,
  openBlockedReason,
  projectParentPath,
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
assert.equal(projectParentPath(PI), "…/me/Desktop", "上级目录取两级");
assert.equal(projectParentPath("D:\\WorkSpace\\Python\\Skill-env"), "…/WorkSpace/Python", "更深的路径也只留两级");
assert.equal(projectParentPath("C:\\work"), "C:/", "没有上级目录名时给盘符");
assert.equal(projectParentPath(""), "", "没有 cwd 时返回空串");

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
  assert.equal(groups[0]!.parent, "…/me/Desktop", "组头带上级目录");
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
  // 上级目录只留两级：浅目录会把盘符带上，深目录从 WorkSpace 起算
  assert.deepEqual(groups.map((group) => group.parent), ["…/me/Temp", "…/D:/work"]);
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
