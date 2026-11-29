/**
 * 运行中「连按两次 Esc 才停止」的状态机。
 *
 * 一次 Esc 就中断任务太容易误触：输入法切走、想关掉补全菜单、手指滑一下都会把
 * 正在跑的活儿停掉，而且停掉之后没法恢复。改成第一次只「上膛」并给一条提示，
 * 窗口期内再按一次才真的停；按了别的键、或者超时，就自动解除。
 *
 * 纯函数，方便在检查脚本里直接断言（见 scripts/checks/esc-stop.check.ts）。
 */

export interface EscStopState {
  /** 已经按过一次，正等第二次 */
  armed: boolean;
  /** 上膛的时间戳，用来判超时 */
  armedAt: number;
}

/** 两次 Esc 之间允许的间隔：太短来不及按，太长等于又回到「一按就停」。 */
export const ESC_STOP_WINDOW_MS = 2000;

export const ESC_STOP_IDLE: EscStopState = { armed: false, armedAt: 0 };

/** 按一次 Esc：窗口期内是第二次就停止，否则只是上膛。 */
export function pressEsc(state: EscStopState, now: number): { action: "arm" | "stop"; state: EscStopState } {
  if (isEscStopArmed(state, now)) {
    return { action: "stop", state: ESC_STOP_IDLE };
  }
  return { action: "arm", state: { armed: true, armedAt: now } };
}

/** 提示要不要继续显示：上膛且还没超时。 */
export function isEscStopArmed(state: EscStopState, now: number): boolean {
  return state.armed && now - state.armedAt >= 0 && now - state.armedAt <= ESC_STOP_WINDOW_MS;
}
