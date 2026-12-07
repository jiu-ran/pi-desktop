import assert from "node:assert/strict";
import { readFileSync, readdirSync, statSync } from "node:fs";
import path from "node:path";

/**
 * CSS 变量守门：用了但从来没定义的 `var(--x)` 是**静默失效**的一类 bug。
 *
 * 浏览器对 `var(--x)` 取不到值有两条路：
 * - 普通属性 → 该声明在计算值阶段变成 invalid，直接不生效（颜色退回继承/初始值）；
 * - 简写属性（`font: 12px var(--sans)`）→ 整条声明作废，字号和行高一起丢掉。
 * 两者都不报错、不提示，只能靠人工比对，所以这里把「用到的变量都有定义」变成一条断言。
 *
 * 判定规则（宁可漏报，不要误报）：
 * - `var(--x, 兜底)` 写了兜底的跳过；
 * - 定义可以来自 CSS 声明、内联 style 绑定（`'--x': …`）、`style.setProperty("--x")`。
 */

const ROOT = path.resolve(import.meta.dirname, "../..");
const UI = path.join(ROOT, "packages/ui/src");

function walk(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir)) {
    const full = path.join(dir, entry);
    if (statSync(full).isDirectory()) walk(full, out);
    else if (/\.(css|vue|ts)$/.test(entry)) out.push(full);
  }
  return out;
}

const files = walk(UI);
const defined = new Set<string>();
/** 变量 → 第一次出现的位置（报错用） */
const used = new Map<string, string>();

for (const file of files) {
  const text = readFileSync(file, "utf8");
  const rel = path.relative(ROOT, file).replace(/\\/g, "/");

  // 定义：CSS 声明 / 内联绑定 / setProperty
  // CSS 声明与内联绑定里的 `'--x': v` 都算定义（引号可有可无）
  for (const match of text.matchAll(/["']?(--[a-zA-Z0-9-]+)["']?\s*:/g)) defined.add(match[1]!);
  for (const match of text.matchAll(/setProperty\(\s*["'`](--[a-zA-Z0-9-]+)/g)) defined.add(match[1]!);

  // 使用：不给兜底的才算
  for (const match of text.matchAll(/var\(\s*(--[a-zA-Z0-9-]+)\s*\)/g)) {
    const name = match[1]!;
    if (!used.has(name)) used.set(name, rel);
  }
}

const missing = [...used].filter(([name]) => !defined.has(name));

// 先自检：这套扫描真的能找到「用了没定义」的情况，否则永远是绿的
{
  const probe = "a { color: var(--definitely-not-a-token); }";
  const found = [...probe.matchAll(/var\(\s*(--[a-zA-Z0-9-]+)\s*\)/g)].map((m) => m[1]!);
  assert.deepEqual(found, ["--definitely-not-a-token"], "扫描规则要能识别无兜底的 var()");
  assert.equal(defined.has("--definitely-not-a-token"), false);
  // 带兜底的写法必须被忽略（否则 git.css 里那批可选覆盖变量会全部误报）
  const withFallback = "a { color: var(--git-group-label, red); }";
  assert.equal([...withFallback.matchAll(/var\(\s*(--[a-zA-Z0-9-]+)\s*\)/g)].length, 0, "有兜底的不算未定义");
}

assert.deepEqual(
  missing.map(([name, at]) => `${name} (${at})`),
  [],
  `这些 CSS 变量从来没定义过，相关声明会静默失效：\n${missing.map(([name, at]) => `  ${name} @ ${at}`).join("\n")}`,
);

/**
 * markstream 的标题字号是 `var(--ms-text-h1..h6)`，默认值按 Tailwind 比例尺写在 rem 上
 * （h1 2.25rem = 36px、h2 1.5rem = 24px）。正文只有 13px，一旦忘了覆盖这些变量，
 * 标题就会突然「撑满两行」，而且不报错 —— 和上面那类静默失效是一回事。
 *
 * 注意 `.md :where(h1)` 那几条只对真 `<h1>` 标签生效，markstream 渲染的是
 * `.heading-node.heading-2`，管不到，所以必须断言变量本身。
 */
{
  const css = readFileSync(path.join(UI, "styles/conversation.css"), "utf8");
  const block = css.match(/\.markstream-vue\.md,\s*\.md \.markstream-vue,\s*\.md\s*\{([\s\S]*?)\}/);
  assert.ok(block, "conversation.css 里要有 markstream 排版变量的统一入口");

  for (const level of [1, 2, 3, 4, 5, 6]) {
    const value = block[1]!.match(new RegExp(`--ms-text-h${level}\s*:\s*([^;]+);`));
    assert.ok(value, `缺少 --ms-text-h${level}：标题会退回 markstream 的 rem 默认值`);
    const size = Number(value[1]!.trim().replace("px", ""));
    assert.ok(Number.isFinite(size) && size > 0, `--ms-text-h${level} 要用 px 数值：${value[1]}`);
    assert.ok(size <= 20, `--ms-text-h${level} = ${size}px 明显大于正文（13px），会把标题撑成巨字`);
  }
  const body = block[1]!.match(/--ms-text-body\s*:\s*([^;]+);/);
  assert.ok(body, "缺少 --ms-text-body");
  const h1 = Number(block[1]!.match(/--ms-text-h1\s*:\s*([\d.]+)px/)![1]);
  assert.ok(h1 > Number(body[1]!.replace("px", "")), "h1 至少要比正文大一点");
}

/**
 * 对话右侧的「用户消息大纲」收起时是一列圆点。
 *
 * 之前是 16×3 的长条（`border-radius: 999px`），投在浅色背景上一排横线比正文更显眼，
 * 而且看不出是「第几轮」。这里守住两件事：形状是圆（宽高相等 + 50% 圆角），
 * 尺寸够小（不会又变回长条），选中状态只靠颜色区分（大小一致，列表不会参差）。
 */
{
  const css = readFileSync(path.join(UI, "styles/conversation.css"), "utf8");
  const rule = css.match(/\.chat-outline button\s*\{([^}]*)\}/);
  assert.ok(rule, "conversation.css 里要有 .chat-outline button 的样式");
  const body = rule[1]!;
  const width = body.match(/width:\s*([\d.]+)px/);
  const height = body.match(/height:\s*([\d.]+)px/);
  assert.ok(width && height, ".chat-outline button 要写死宽高，才能保证是圆点");
  assert.equal(width[1], height[1], `大纲圆点要正圆：${width[1]}×${height[1]}px`);
  assert.ok(Number(width[1]) <= 10, `大纲圆点不能又变成长条：宽 ${width[1]}px`);
  assert.ok(/border-radius:\s*50%/.test(body), "大纲圆点要用 50% 圆角");

  const active = css.match(/\.chat-outline button\.active\s*\{([^}]*)\}/);
  assert.ok(active, "缺少 .chat-outline button.active");
  assert.ok(!/width:/.test(active[1]!), "选中状态不该改宽度（大小参差会破坏点列节奏）");
  assert.ok(/background:\s*var\(--accent\)/.test(active[1]!), "选中状态要用主题强调色");
}
