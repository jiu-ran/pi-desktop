import assert from "node:assert/strict";
import { ESC_STOP_IDLE, ESC_STOP_WINDOW_MS, isEscStopArmed, pressEsc } from "../../packages/ui/src/shared/esc-stop.ts";

/**
 * 运行中连按两次 Esc 才停止。
 *
 * 以前一次 Esc 就把正在跑的任务停掉：切输入法、关补全菜单、手滑都会误触，
 * 而停掉之后没法恢复。这里断言状态机本身的行为，以及 Composer 真的接上了它。
 */

// 第一次：只上膛，不停止
{
  const first = pressEsc(ESC_STOP_IDLE, 1000);
  assert.equal(first.action, "arm", "第一次 Esc 只能上膛");
  assert.equal(first.state.armed, true);
  assert.equal(isEscStopArmed(first.state, 1000), true, "刚按完要显示提示");
}

// 窗口期内第二次：停止
{
  const first = pressEsc(ESC_STOP_IDLE, 1000);
  const second = pressEsc(first.state, 1000 + ESC_STOP_WINDOW_MS);
  assert.equal(second.action, "stop", "窗口期内再按一次才真的停");
  assert.deepEqual(second.state, ESC_STOP_IDLE, "停完要清空状态，别把下一次 Esc 也当成第二次");
}

// 超时后再按：重新上膛，不停止（间隔太久等于重来）
{
  const first = pressEsc(ESC_STOP_IDLE, 1000);
  const late = pressEsc(first.state, 1000 + ESC_STOP_WINDOW_MS + 1);
  assert.equal(late.action, "arm", "超时后应该是新的一次上膛");
  assert.equal(isEscStopArmed(first.state, 1000 + ESC_STOP_WINDOW_MS + 1), false, "超时后提示要消失");
}

// 连按两次之后第三次：又是上膛（不会连着停两次）
{
  const stop = pressEsc(pressEsc(ESC_STOP_IDLE, 0).state, 100).state;
  const again = pressEsc(stop, 200);
  assert.equal(again.action, "arm", "停止之后的下一按必须重新上膛");
}

// 边界：恰好等于窗口期算「还在窗口内」，多 1ms 就超时
{
  const armed = { armed: true, armedAt: 0 };
  assert.equal(isEscStopArmed(armed, ESC_STOP_WINDOW_MS), true);
  assert.equal(isEscStopArmed(armed, ESC_STOP_WINDOW_MS + 1), false);
  assert.equal(isEscStopArmed(ESC_STOP_IDLE, 0), false, "没上膛时不能显示提示");
}

// 窗口长度本身要合理：太短来不及按，太长又变成「一按就停」
assert.ok(ESC_STOP_WINDOW_MS >= 1200 && ESC_STOP_WINDOW_MS <= 3000, `窗口期 ${ESC_STOP_WINDOW_MS}ms 不合理`);

// Composer 必须真的走这个状态机，而不是还留着「一按就停」
{
  const { readFileSync } = await import("node:fs");
  const path = await import("node:path");
  const file = path.resolve(import.meta.dirname, "../../packages/ui/src/components/chat/Composer.vue");
  const source = readFileSync(file, "utf8");
  assert.match(source, /pressEsc\(escStop\.value, Date\.now\(\)\)/, "Esc 处理要走 pressEsc 状态机");
  assert.doesNotMatch(
    source,
    /event\.key === "Escape" && ws\.value\?\.streaming\) stop\(\);/,
    "不能再保留「一次 Esc 直接停止」的旧逻辑",
  );
  assert.match(source, /再按一次 Esc 停止当前任务/, "第一次 Esc 要给出提示，否则用户不知道为什么没停");
  assert.match(source, /if \(event\.repeat\) return;/, "按住 Esc 的重复事件不能当成第二下");
}
