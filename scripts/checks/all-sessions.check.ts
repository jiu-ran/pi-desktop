import assert from "node:assert/strict";
import {
  filterAllSessions,
  openBlockedReason,
  scopeCounts,
  sessionProject,
  projectParentPath,
  type AllSessionItem,
} from "../../packages/ui/src/shared/all-sessions.ts";

/**
 * 「全部对话」（跨项目，相当于 CLI 的 /resume --all）的筛选与排序。
 *
 * 这里钉住的是用户能感知的行为：搜索要能按标题 / 项目名 / 路径命中、多个关键词
 * 要同时满足、「当前项目」范围不能把别的项目的对话混进来、项目目录没了要拦住。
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

const pi = session({ title: "修 Markdown 标题字号", cwd: "C:\\Users\\me\\Desktop\\pi-desktop", timestamp: NOW });
const other = session({ title: "重排深色主题", cwd: "C:\\work\\thinkrail", timestamp: NOW - 60_000 });
const older = session({ title: "修 Esc 打断", cwd: "C:\\Users\\me\\Desktop\\pi-desktop", timestamp: NOW - 120_000 });

// 项目名 / 路径缩短
assert.equal(sessionProject(pi), "pi-desktop", "项目名取 cwd 末段");
assert.equal(sessionProject(session({ title: "x", cwd: "C:/work/thinkrail", project: "显式项目名" })), "显式项目名", "有 project 字段就用它");
// 路径栏只显示上级目录（项目名已经在旁边了），用来区分同名项目
assert.equal(projectParentPath("C:\\Users\\me\\Desktop\\pi-desktop"), "…/me/Desktop", "路径取上级两级");
assert.equal(projectParentPath("D:\\WorkSpace\\Python\\Skill-env"), "…/WorkSpace/Python", "更深的路径也只留两级");
assert.equal(projectParentPath("C:\\work"), "C:/", "没有上级目录名时给盘符");
assert.equal(projectParentPath(""), "", "没有 cwd 时返回空串");

// 没有关键词：时间倒序
{
  const list = filterAllSessions([older, pi, other]);
  assert.deepEqual(
    list.map((item) => item.title),
    ["修 Markdown 标题字号", "重排深色主题", "修 Esc 打断"],
    "默认按时间倒序",
  );
}

// 标题命中排在「只命中项目」的前面
{
  const hitTitle = session({ title: "thinkrail 部署脚本", cwd: "C:\\work\\other", timestamp: NOW - 10_000 });
  const list = filterAllSessions([hitTitle, other], { query: "thinkrail" });
  assert.deepEqual(
    list.map((item) => item.title),
    ["thinkrail 部署脚本", "重排深色主题"],
    "标题命中优先，其次才是项目名命中",
  );
}

// 多个关键词要同时满足
{
  assert.equal(filterAllSessions([pi, other], { query: "标题 字号" }).length, 1, "两个词都命中的才留");
  assert.equal(filterAllSessions([pi, other], { query: "标题 不存在" }).length, 0, "有一个词没命中就排除");
}

// 大小写 / 分隔符不敏感
{
  assert.equal(filterAllSessions([pi], { query: "MARKDOWN" }).length, 1, "搜索不区分大小写");
  assert.equal(filterAllSessions([pi], { query: "desktop/pi-desktop" }).length, 1, "路径用 / 也能命中（反斜杠会被归一）");
}

// 范围切换
{
  const counts = scopeCounts([pi, other, older], "C:\\Users\\me\\Desktop\\pi-desktop");
  assert.deepEqual(counts, { all: 3, current: 2 }, "计数：全部 3、当前项目 2");
  const scoped = filterAllSessions([pi, other, older], {
    scope: "current",
    currentCwd: "C:\\Users\\me\\Desktop\\pi-desktop",
  });
  assert.deepEqual(scoped.map((item) => item.title), ["修 Markdown 标题字号", "修 Esc 打断"], "只看当前项目");
  // 当前项目还没打开（没有 cwd）时不能把所有会话都当成「当前项目」
  assert.deepEqual(filterAllSessions([pi, other], { scope: "current", currentCwd: "" }), [], "没有当前项目时列表为空");
  assert.deepEqual(scopeCounts([pi, other], ""), { all: 2, current: 0 }, "没有当前项目时计数为 0");
}

// 搜索 + 范围叠加
{
  const scoped = filterAllSessions([pi, other, older], {
    scope: "current",
    currentCwd: "C:\\Users\\me\\Desktop\\pi-desktop",
    query: "esc",
  });
  assert.deepEqual(scoped.map((item) => item.title), ["修 Esc 打断"], "范围与搜索要同时生效");
}

// 打开前的拦截
{
  assert.equal(openBlockedReason(pi), "", "正常会话可以直接打开");
  assert.match(openBlockedReason(session({ title: "x", missing: true })), /项目目录已不存在/, "项目目录没了要拦住");
  assert.match(openBlockedReason(session({ title: "y", cwd: "" })), /没有记录项目目录/, "没有 cwd 要拦住");
  assert.notEqual(openBlockedReason(undefined), "", "没选中时给出理由");
}

// 排序稳定性：同分时按时间，再按路径，避免每次打开顺序都变
{
  const a = session({ title: "同名", path: "/b.jsonl", timestamp: NOW });
  const b = session({ title: "同名", path: "/a.jsonl", timestamp: NOW });
  assert.deepEqual(
    filterAllSessions([a, b]).map((item) => item.path),
    ["/a.jsonl", "/b.jsonl"],
    "同分同时间时按路径稳定排序",
  );
}
